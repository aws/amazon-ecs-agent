//go:build linux && sudo
// +build linux,sudo

// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//	http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

package csiclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	v1 "k8s.io/api/core/v1"
)

const (
	// csiDriverImage is the EBS CSI driver image built for this test by the
	// ebs-csi-driver-integ-image Makefile target.
	csiDriverImage = "ebs-csi-driver:integ-test"
	// xfsVolumeSizeBytes is the size of the loop device the test formats. XFS
	// needs at least 300 MiB.
	xfsVolumeSizeBytes = 1 << 30
)

// TestNodeStageVolumeXfsReflink stages a loop device as an XFS volume through
// the EBS CSI driver image and checks that the volume mounts on the host
// kernel. It also checks that file clones work on the volume on kernels that
// support XFS reflink. On older kernels it checks that the driver formats the
// volume without reflink.
func TestNodeStageVolumeXfsReflink(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", csiDriverImage).CombinedOutput()
	require.NoError(t, err, "EBS CSI driver image %q not found. Build it with "+
		"'make ebs-csi-driver-integ-image': %s", csiDriverImage, out)

	workDir, err := os.MkdirTemp("/mnt", "ebs-csi-integ-")
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := os.RemoveAll(workDir); err != nil {
			t.Logf("failed to remove %s: %v", workDir, err)
		}
	})
	socketDir := filepath.Join(workDir, "socket")
	stagingPath := filepath.Join(workDir, "staging")
	require.NoError(t, os.MkdirAll(socketDir, 0700))
	require.NoError(t, os.MkdirAll(stagingPath, 0700))

	devicePath := attachLoopDevice(t, ctx, filepath.Join(workDir, "volume.img"))
	socketPath := startCSIDriver(t, ctx, csiDriverImage, socketDir, workDir)

	client := NewCSIClient(socketPath)
	t.Cleanup(func() { unstageVolume(t, client, stagingPath) })
	err = client.NodeStageVolume(ctx, "vol-integ", map[string]string{"devicePath": devicePath},
		stagingPath, "xfs", v1.ReadWriteOnce, nil, nil, nil, nil)
	require.NoError(t, err)

	require.Equal(t, "xfs", mountFSType(t, stagingPath), "staging path is not mounted as XFS")

	// Write a 1 MiB file of random data to the volume and clone it with the
	// FICLONE ioctl. A clone only works when the volume was formatted with XFS
	// reflink on. The test calls FICLONE directly because copy tools such as
	// cp fall back to a full copy when a clone fails, which would hide a
	// volume formatted without reflink.
	src := filepath.Join(stagingPath, "src")
	data := make([]byte, 1<<20)
	_, err = rand.Read(data)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(src, data, 0600))
	cloneErr := cloneFile(filepath.Join(stagingPath, "clone"), src)

	if kernelSupportsXfsReflink(t) {
		require.NoError(t, cloneErr, "file clone failed, so the volume was formatted without XFS reflink")
		clone, err := os.ReadFile(filepath.Join(stagingPath, "clone"))
		require.NoError(t, err)
		assert.True(t, bytes.Equal(data, clone), "cloned file does not match the source")
	} else {
		assert.ErrorIs(t, cloneErr, unix.EOPNOTSUPP,
			"file clone should fail on kernels older than 4.16, where the driver turns off XFS reflink")
	}
}

// unstageVolume unstages the volume through the driver. If that fails, it
// unmounts the staging path directly, so that the loop device can be detached.
func unstageVolume(t *testing.T, client csiClient, stagingPath string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := client.NodeUnstageVolume(ctx, "vol-integ", stagingPath); err != nil {
		t.Errorf("NodeUnstageVolume failed: %v", err)
		if mountFSType(t, stagingPath) != "" {
			if err := unix.Unmount(stagingPath, 0); err != nil {
				t.Logf("failed to unmount %s: %v", stagingPath, err)
			}
		}
	}
}

// attachLoopDevice creates a sparse file at path and attaches it to a loop
// device. It returns the loop device path.
func attachLoopDevice(t *testing.T, ctx context.Context, path string) string {
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(xfsVolumeSizeBytes))
	require.NoError(t, f.Close())

	out, err := exec.CommandContext(ctx, "losetup", "--find", "--show", path).CombinedOutput()
	require.NoError(t, err, "losetup failed: %s", out)
	device := strings.TrimSpace(string(out))
	t.Cleanup(func() {
		if out, err := exec.Command("losetup", "--detach", device).CombinedOutput(); err != nil {
			t.Logf("losetup --detach %s failed: %v: %s", device, err, out)
		}
	})
	return device
}

// startCSIDriver runs the driver image with the access it needs to format and
// mount volumes: privileged, the host /dev, a shared mount directory and a
// socket directory. It waits for the socket and returns its path. mountRoot is
// shared with the container so that mounts the driver makes there are visible
// on the host.
func startCSIDriver(t *testing.T, ctx context.Context, image, socketDir, mountRoot string) string {
	name := "ebs-csi-integ-" + strconv.Itoa(os.Getpid())
	out, err := exec.CommandContext(ctx, "docker", "run", "--detach", "--name", name, "--privileged",
		"--volume", "/dev:/dev:rshared",
		"--volume", mountRoot+":"+mountRoot+":rshared",
		"--volume", socketDir+":/csi-driver",
		image, "--endpoint=unix:///csi-driver/csi-driver.sock").CombinedOutput()
	require.NoError(t, err, "docker run failed: %s", out)
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
			t.Logf("EBS CSI driver logs:\n%s", logs)
		}
		exec.Command("docker", "rm", "--force", name).Run()
	})

	socketPath := filepath.Join(socketDir, "csi-driver.sock")
	require.Eventually(t, func() bool {
		_, err := os.Stat(socketPath)
		return err == nil
	}, 30*time.Second, 500*time.Millisecond, "EBS CSI driver socket %s did not appear", socketPath)
	return socketPath
}

// mountFSType returns the file system type mounted at path, or an empty
// string if nothing is mounted there.
func mountFSType(t *testing.T, path string) string {
	mountInfo, err := os.ReadFile("/proc/self/mountinfo")
	require.NoError(t, err)
	// Each line has the mount point in field 5 and the file system type right
	// after the "-" separator.
	for _, line := range strings.Split(string(mountInfo), "\n") {
		before, after, found := strings.Cut(line, " - ")
		fields, typeFields := strings.Fields(before), strings.Fields(after)
		if found && len(fields) > 4 && fields[4] == path && len(typeFields) > 0 {
			return typeFields[0]
		}
	}
	return ""
}

// cloneFile creates dst as a clone of src with the FICLONE ioctl, which shares
// data blocks between the two files instead of copying them.
func cloneFile(dst, src string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()
	dstFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer dstFile.Close()
	return unix.IoctlFileClone(int(dstFile.Fd()), int(srcFile.Fd()))
}

// kernelSupportsXfsReflink reports whether the running kernel is 4.16 or
// newer, where XFS reflink is a stable feature.
func kernelSupportsXfsReflink(t *testing.T) bool {
	var uts unix.Utsname
	require.NoError(t, unix.Uname(&uts))
	release := unix.ByteSliceToString(uts.Release[:])
	var major, minor int
	_, err := fmt.Sscanf(release, "%d.%d", &major, &minor)
	require.NoError(t, err, "could not parse kernel release %q", release)
	t.Logf("kernel release %s", release)
	return major > 4 || (major == 4 && minor >= 16)
}
