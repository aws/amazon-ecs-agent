// Copyright 2018 Amazon.com, Inc. or its affiliates. All Rights Reserved.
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

package gpu

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"

	mock_gpu "github.com/aws/amazon-ecs-agent/ecs-init/gpu/mocks"

	"github.com/NVIDIA/go-nvml/pkg/nvml"
	"github.com/cihub/seelog"
	"github.com/golang/mock/gomock"
	_ "github.com/golang/mock/mockgen/model"
	"github.com/stretchr/testify/assert"
)

func TestNVMLInitialize(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	InitializeNVML = func() error {
		return nil
	}
	defer func() {
		InitializeNVML = InitNVML
	}()
	err := nvidiaGPUManager.Initialize()
	assert.NoError(t, err)
}

func TestNVMLInitializeError(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	InitializeNVML = func() error {
		return errors.New("error initializing nvml")
	}
	defer func() {
		InitializeNVML = InitNVML
	}()
	err := nvidiaGPUManager.Initialize()
	assert.Error(t, err)
}

func TestDeviceCount(t *testing.T) {
	NvmlGetDeviceCount = func() (int, error) {
		return 1, nil
	}
	defer func() {
		NvmlGetDeviceCount = GetDeviceCount
	}()
	count, err := NvmlGetDeviceCount()
	assert.Equal(t, int(1), count)
	assert.NoError(t, err)
}

func TestDeviceCountError(t *testing.T) {
	NvmlGetDeviceCount = func() (int, error) {
		return 0, errors.New("device count error")
	}
	defer func() {
		NvmlGetDeviceCount = GetDeviceCount
	}()
	_, err := NvmlGetDeviceCount()
	assert.Error(t, err)
}

func TestGetGPUDeviceIDs(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	nvidiaGPUManager := NewNvidiaGPUManager()

	// Mock NvmlGetDeviceCount
	oldNvmlGetDeviceCount := NvmlGetDeviceCount
	NvmlGetDeviceCount = func() (int, error) {
		return 2, nil
	}
	defer func() {
		NvmlGetDeviceCount = oldNvmlGetDeviceCount
	}()

	// Mock DeviceGetHandleByIndex and DeviceGetUUID
	oldDeviceGetHandleByIndex := nvml.DeviceGetHandleByIndex
	oldDeviceGetUUID := nvml.DeviceGetUUID

	mockDevice1 := mock_gpu.NewMockGPUDevice(ctrl)
	mockDevice2 := mock_gpu.NewMockGPUDevice(ctrl)

	nvml.DeviceGetHandleByIndex = func(idx int) (nvml.Device, nvml.Return) {
		if idx == 0 {
			return mockDevice1, nvml.SUCCESS
		}
		return mockDevice2, nvml.SUCCESS
	}

	mockDevice1.EXPECT().GetUUID().Return("gpu-0123", nvml.SUCCESS)
	mockDevice2.EXPECT().GetUUID().Return("gpu-1234", nvml.SUCCESS)
	// The device loop now probes virtualization mode to gate MPS; these are not vGPUs.
	mockDevice1.EXPECT().GetVirtualizationMode().Return(nvml.GPU_VIRTUALIZATION_MODE_NONE, nvml.SUCCESS)
	mockDevice2.EXPECT().GetVirtualizationMode().Return(nvml.GPU_VIRTUALIZATION_MODE_NONE, nvml.SUCCESS)

	defer func() {
		nvml.DeviceGetHandleByIndex = oldDeviceGetHandleByIndex
		nvml.DeviceGetUUID = oldDeviceGetUUID
	}()

	// Call the function and assert
	gpuIDs, err := nvidiaGPUManager.GetGPUDeviceIDs()
	assert.NoError(t, err)
	assert.Equal(t, []string{"gpu-0123", "gpu-1234"}, gpuIDs)
}

func TestGetGPUDeviceIDsCountError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	nvidiaGPUManager := NewNvidiaGPUManager()

	// Mock NvmlGetDeviceCount
	oldNvmlGetDeviceCount := NvmlGetDeviceCount
	NvmlGetDeviceCount = func() (int, error) {
		return 0, errors.New("device count error")
	}
	defer func() {
		NvmlGetDeviceCount = oldNvmlGetDeviceCount
	}()

	// Call the function and assert
	gpuIDs, err := nvidiaGPUManager.GetGPUDeviceIDs()
	assert.Error(t, err)
	assert.Empty(t, gpuIDs)
}

func TestGetGPUDeviceIDsDeviceError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	nvidiaGPUManager := NewNvidiaGPUManager()

	// Mock NvmlGetDeviceCount
	oldNvmlGetDeviceCount := NvmlGetDeviceCount
	NvmlGetDeviceCount = func() (int, error) {
		return 1, nil
	}
	defer func() {
		NvmlGetDeviceCount = oldNvmlGetDeviceCount
	}()

	// Mock DeviceGetHandleByIndex to return an error
	oldDeviceGetHandleByIndex := nvml.DeviceGetHandleByIndex
	nvml.DeviceGetHandleByIndex = func(int) (nvml.Device, nvml.Return) {
		return nil, nvml.ERROR_UNKNOWN
	}
	defer func() {
		nvml.DeviceGetHandleByIndex = oldDeviceGetHandleByIndex
	}()

	// Call the function and assert
	gpuIDs, err := nvidiaGPUManager.GetGPUDeviceIDs()
	assert.Error(t, err)
	assert.Empty(t, gpuIDs)
}

func TestNVMLShutdown(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	ShutdownNVML = func() error {
		return nil
	}
	defer func() {
		ShutdownNVML = ShutdownNVMLib
	}()
	err := nvidiaGPUManager.Shutdown()
	assert.NoError(t, err)
}

func TestNVMLShutdownError(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	ShutdownNVML = func() error {
		return errors.New("error shutting down nvml")
	}
	defer func() {
		ShutdownNVML = ShutdownNVMLib
	}()
	err := nvidiaGPUManager.Shutdown()
	assert.Error(t, err)
}

func TestNVMLDriverVersion(t *testing.T) {
	driverVersion := "396.44"
	nvidiaGPUManager := NewNvidiaGPUManager()
	NvmlGetDriverVersion = func() (string, error) {
		return driverVersion, nil
	}
	defer func() {
		NvmlGetDriverVersion = GetNvidiaDriverVersion
	}()
	version, err := nvidiaGPUManager.GetDriverVersion()
	assert.NoError(t, err)
	assert.Equal(t, driverVersion, version)
}

func TestNVMLDriverVersionError(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	NvmlGetDriverVersion = func() (string, error) {
		return "", errors.New("error getting version")
	}
	defer func() {
		NvmlGetDriverVersion = GetNvidiaDriverVersion
	}()
	_, err := nvidiaGPUManager.GetDriverVersion()
	assert.Error(t, err)
}

func TestGPUDetection(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	MatchFilePattern = func(string) ([]string, error) {
		return []string{"/dev/nvidia0", "/dev/nvidia1"}, nil
	}
	defer func() {
		MatchFilePattern = FilePatternMatch
	}()
	err := nvidiaGPUManager.DetectGPUDevices()
	assert.NoError(t, err)
}

func TestGPUDetectionFailure(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	MatchFilePattern = func(pattern string) ([]string, error) {
		return nil, errors.New("gpu failure")
	}
	defer func() {
		MatchFilePattern = FilePatternMatch
	}()
	err := nvidiaGPUManager.DetectGPUDevices()
	assert.Error(t, err)
}

func TestGPUDetectionNotFound(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	MatchFilePattern = func(pattern string) ([]string, error) {
		return nil, nil
	}
	defer func() {
		MatchFilePattern = FilePatternMatch
	}()
	err := nvidiaGPUManager.DetectGPUDevices()
	assert.Equal(t, err, ErrNoGPUDeviceFound)
}

func TestSaveGPUState(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	nvidiaGPUManager.(*NvidiaGPUManager).DriverVersion = "396.44"
	WriteContentToFile = func(string, []byte, os.FileMode) error {
		return nil
	}
	defer func() {
		WriteContentToFile = WriteToFile
	}()
	err := nvidiaGPUManager.SaveGPUState()
	assert.NoError(t, err)
}

func TestSaveGPUStateError(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	nvidiaGPUManager.(*NvidiaGPUManager).DriverVersion = "396.44"
	WriteContentToFile = func(string, []byte, os.FileMode) error {
		return errors.New("cannot write to disk")
	}
	defer func() {
		WriteContentToFile = WriteToFile
	}()
	err := nvidiaGPUManager.SaveGPUState()
	assert.Error(t, err)
}

func TestSetupNoGPU(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	MatchFilePattern = func(pattern string) ([]string, error) {
		return nil, nil
	}
	defer func() {
		MatchFilePattern = FilePatternMatch
	}()
	err := nvidiaGPUManager.Setup()
	assert.NoError(t, err)
}

func runGPUSetup(t *testing.T, stat func(string) (os.FileInfo, error), serviceState string) (*NvidiaGPUManager, []byte) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	driverVersion := "396.44"
	nvidiaGPUManager := NewNvidiaGPUManager()

	MatchFilePattern = func(string) ([]string, error) {
		return []string{"/dev/nvidia0", "/dev/nvidia1"}, nil
	}

	InitializeNVML = func() error {
		return nil
	}

	NvmlGetDriverVersion = func() (string, error) {
		return driverVersion, nil
	}

	NvmlGetDeviceCount = func() (int, error) {
		return 2, nil
	}

	mockDevice1 := mock_gpu.NewMockGPUDevice(ctrl)
	mockDevice2 := mock_gpu.NewMockGPUDevice(ctrl)
	// GetGPUDeviceIDs derives each UUID (once) and probes virtualization mode;
	// DetectGPUMemory then resolves handles by that UUID.
	mockDevice1.EXPECT().GetUUID().Return("gpu-0123", nvml.SUCCESS)
	mockDevice2.EXPECT().GetUUID().Return("gpu-1234", nvml.SUCCESS)
	// The device loop now probes virtualization mode to gate MPS; these are not vGPUs.
	mockDevice1.EXPECT().GetVirtualizationMode().Return(nvml.GPU_VIRTUALIZATION_MODE_NONE, nvml.SUCCESS)
	mockDevice2.EXPECT().GetVirtualizationMode().Return(nvml.GPU_VIRTUALIZATION_MODE_NONE, nvml.SUCCESS)
	// DetectGPUMemory reads NVML v2 memory (usable = Total - Reserved). Use
	// round numbers: 16 GiB total, 512 MiB reserved -> 16384 - 512 = 15872 MiB.
	mockDevice1.EXPECT().GetMemoryInfo_v2().Return(nvml.Memory_v2{
		Total:    16384 * bytesPerMiB,
		Reserved: 512 * bytesPerMiB,
	}, nvml.SUCCESS)
	mockDevice2.EXPECT().GetMemoryInfo_v2().Return(nvml.Memory_v2{
		Total:    16384 * bytesPerMiB,
		Reserved: 512 * bytesPerMiB,
	}, nvml.SUCCESS)

	// GetGPUDeviceIDs enumerates by index; DetectGPUMemory resolves handles by UUID.
	oldDeviceGetHandleByIndex := nvml.DeviceGetHandleByIndex
	nvml.DeviceGetHandleByIndex = func(idx int) (nvml.Device, nvml.Return) {
		if idx == 0 {
			return mockDevice1, nvml.SUCCESS
		}
		return mockDevice2, nvml.SUCCESS
	}
	oldDeviceGetHandleByUUID := nvml.DeviceGetHandleByUUID
	nvml.DeviceGetHandleByUUID = func(uuid string) (nvml.Device, nvml.Return) {
		if uuid == "gpu-0123" {
			return mockDevice1, nvml.SUCCESS
		}
		return mockDevice2, nvml.SUCCESS
	}

	var savedJSON []byte
	WriteContentToFile = func(_ string, data []byte, _ os.FileMode) error {
		savedJSON = data
		return nil
	}

	ShutdownNVML = func() error {
		return nil
	}

	// Stub the host probes so Setup records deterministic MPS and DCGM facts.
	oldStatFile := statFile
	statFile = stat
	restoreExec := stubExec(serviceState)

	defer func() {
		MatchFilePattern = FilePatternMatch
		InitializeNVML = InitNVML
		NvmlGetDriverVersion = GetNvidiaDriverVersion
		NvmlGetDeviceCount = GetDeviceCount
		nvml.DeviceGetHandleByIndex = oldDeviceGetHandleByIndex
		nvml.DeviceGetHandleByUUID = oldDeviceGetHandleByUUID
		WriteContentToFile = WriteToFile
		ShutdownNVML = ShutdownNVMLib
		statFile = oldStatFile
		restoreExec()
	}()

	err := nvidiaGPUManager.Setup()
	assert.NoError(t, err)
	return nvidiaGPUManager.(*NvidiaGPUManager), savedJSON
}

func TestGPUSetupSuccessful(t *testing.T) {
	driverVersion := "396.44"
	manager, savedJSON := runGPUSetup(t, func(string) (os.FileInfo, error) { return nil, nil }, "enabled\n")
	assert.Equal(t, driverVersion, manager.DriverVersion)
	assert.Equal(t, []string{"gpu-0123", "gpu-1234"}, manager.GPUIDs)
	// Setup must record per-GPU usable memory (v2 Total - Reserved) per UUID.
	assert.Equal(t, map[string]uint64{"gpu-0123": 15872, "gpu-1234": 15872}, manager.GPUMemoryMiB)
	// Setup must persist the MPS gating facts gathered from the host and devices.
	assert.True(t, manager.MpsControlBinaryPresent)
	assert.True(t, manager.MpsServiceEnabled)
	assert.False(t, manager.HasVGPU)
	// Setup must persist whether DCGM and dcgm-init are installed (statFile reports both present).
	assert.True(t, manager.DcgmEnabled)
	assert.Contains(t, string(savedJSON), `"DcgmEnabled":true`)
}

func TestGPUSetupRecordsDcgmFact(t *testing.T) {
	cases := []struct {
		name         string
		hostengine   bool
		dcgmInit     bool
		serviceState string // what `systemctl is-enabled` prints
		want         bool
	}{
		{"both installed and enabled", true, true, "enabled\n", true},
		{"both installed, service disabled", true, true, "disabled\n", false},
		{"nv-hostengine only", true, false, "enabled\n", false},
		{"dcgm-init only", false, true, "enabled\n", false},
		{"neither installed", false, false, "enabled\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stat := func(path string) (os.FileInfo, error) {
				switch {
				case path == nvHostengineBinary && tc.hostengine,
					path == dcgmInitBinary && tc.dcgmInit,
					path != nvHostengineBinary && path != dcgmInitBinary:
					return nil, nil
				}
				return nil, os.ErrNotExist
			}
			manager, savedJSON := runGPUSetup(t, stat, tc.serviceState)
			assert.Equal(t, tc.want, manager.DcgmEnabled)

			// Decode into a map: keys are matched case-sensitively here, unlike
			// json.Unmarshal into a struct, so the exact key the agent expects is pinned.
			var saved map[string]interface{}
			assert.NoError(t, json.Unmarshal(savedJSON, &saved))
			got, ok := saved["DcgmEnabled"]
			assert.True(t, ok, `saved JSON must contain the key "DcgmEnabled": %s`, savedJSON)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestDetectGPUMemory covers the happy path plus the fail-open branches: a
// per-device NVML error skips only that device, and a total < reserved reading
// is treated as bad data and skipped, so a flaky call never fails discovery.
func TestDetectGPUMemory(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	nvidiaGPUManager := NewNvidiaGPUManager().(*NvidiaGPUManager)
	// Memory detection iterates the UUIDs already discovered by GetGPUDeviceIDs.
	nvidiaGPUManager.GPUIDs = []string{"gpu-good", "gpu-memerr", "gpu-baddata"}

	good := mock_gpu.NewMockGPUDevice(ctrl)
	good.EXPECT().GetMemoryInfo_v2().Return(nvml.Memory_v2{
		Total:    24576 * bytesPerMiB,
		Reserved: 768 * bytesPerMiB,
	}, nvml.SUCCESS)

	memErr := mock_gpu.NewMockGPUDevice(ctrl)
	memErr.EXPECT().GetMemoryInfo_v2().Return(nvml.Memory_v2{}, nvml.ERROR_UNKNOWN)

	badData := mock_gpu.NewMockGPUDevice(ctrl)
	badData.EXPECT().GetMemoryInfo_v2().Return(nvml.Memory_v2{
		Total:    512 * bytesPerMiB,
		Reserved: 1024 * bytesPerMiB,
	}, nvml.SUCCESS)

	oldDeviceGetHandleByUUID := nvml.DeviceGetHandleByUUID
	nvml.DeviceGetHandleByUUID = func(uuid string) (nvml.Device, nvml.Return) {
		switch uuid {
		case "gpu-good":
			return good, nvml.SUCCESS
		case "gpu-memerr":
			return memErr, nvml.SUCCESS
		default:
			return badData, nvml.SUCCESS
		}
	}
	defer func() {
		nvml.DeviceGetHandleByUUID = oldDeviceGetHandleByUUID
	}()

	memory := nvidiaGPUManager.DetectGPUMemory()
	// Only the good device is reported; the NVML error and bad-data devices are skipped.
	assert.Equal(t, map[string]uint64{"gpu-good": 23808}, memory)
}

// TestDetectGPUMemoryHandleError verifies a device whose handle cannot be resolved
// by UUID is skipped, while other devices are still reported.
func TestDetectGPUMemoryHandleError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	nvidiaGPUManager := NewNvidiaGPUManager().(*NvidiaGPUManager)
	nvidiaGPUManager.GPUIDs = []string{"gpu-good", "gpu-nohandle"}

	good := mock_gpu.NewMockGPUDevice(ctrl)
	good.EXPECT().GetMemoryInfo_v2().Return(nvml.Memory_v2{
		Total:    24576 * bytesPerMiB,
		Reserved: 768 * bytesPerMiB,
	}, nvml.SUCCESS)

	oldDeviceGetHandleByUUID := nvml.DeviceGetHandleByUUID
	nvml.DeviceGetHandleByUUID = func(uuid string) (nvml.Device, nvml.Return) {
		if uuid == "gpu-good" {
			return good, nvml.SUCCESS
		}
		return nil, nvml.ERROR_NOT_FOUND
	}
	defer func() {
		nvml.DeviceGetHandleByUUID = oldDeviceGetHandleByUUID
	}()

	memory := nvidiaGPUManager.DetectGPUMemory()
	assert.Equal(t, map[string]uint64{"gpu-good": 23808}, memory)
}

func TestSetupNVMLError(t *testing.T) {
	nvidiaGPUManager := NewNvidiaGPUManager()
	MatchFilePattern = func(pattern string) ([]string, error) {
		return []string{"/dev/nvidia0", "/dev/nvidia1"}, nil
	}
	InitializeNVML = func() error {
		return errors.New("error initializing nvml")
	}
	ShutdownNVML = func() error {
		return nil
	}
	defer func() {
		MatchFilePattern = FilePatternMatch
		InitializeNVML = InitNVML
		ShutdownNVML = ShutdownNVMLib
	}()
	err := nvidiaGPUManager.Setup()
	assert.Error(t, err)
}

// stubExec makes execCommand return a process whose stdout is the given text.
// It re-execs the test binary running TestHelperProcess, the standard Go idiom
// for faking exec.Command output without a real systemctl.
func stubExec(output string) func() {
	orig := execCommand
	execCommand = func(name string, args ...string) *exec.Cmd {
		cs := []string{"-test.run=TestHelperProcess", "--", output}
		cmd := exec.Command(os.Args[0], cs...)
		cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1"}
		return cmd
	}
	return func() { execCommand = orig }
}

// TestHelperProcess is not a real test; it is the fake subprocess stubExec spawns.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	// Last arg is the stdout to emit.
	args := os.Args
	fmt.Fprint(os.Stdout, args[len(args)-1])
	os.Exit(0)
}

func TestDetectMPSControlBinary(t *testing.T) {
	orig := statFile
	defer func() { statFile = orig }()

	statFile = func(string) (os.FileInfo, error) { return nil, nil }
	assert.True(t, detectMpsControlBinary(), "binary present -> true")

	statFile = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	assert.False(t, detectMpsControlBinary(), "binary absent -> false")
}

func TestDcgmHostPaths(t *testing.T) {
	assert.Equal(t, "/usr/bin/nv-hostengine", nvHostengineBinary)
	assert.Equal(t, "/usr/libexec/dcgm-init", dcgmInitBinary)
	assert.Equal(t, "dcgm-init.service", dcgmInitServiceName)
}

func TestDetectDcgm(t *testing.T) {
	oldStatFile := statFile
	defer func() { statFile = oldStatFile }()

	cases := []struct {
		name         string
		hostengine   bool
		dcgmInit     bool
		serviceState string // what `systemctl is-enabled dcgm-init.service` prints
		want         bool
		wantsExec    bool // whether the service state is expected to be consulted
	}{
		{"installed and enabled", true, true, "enabled\n", true, true},
		{"installed and enabled-runtime", true, true, "enabled-runtime\n", true, true},
		{"installed but disabled", true, true, "disabled\n", false, true},
		{"installed but masked", true, true, "masked\n", false, true},
		{"installed, static unit", true, true, "static\n", false, true},
		{"installed, unit not found (no output)", true, true, "", false, true},
		{"nv-hostengine only", true, false, "enabled\n", false, false},
		{"dcgm-init only", false, true, "enabled\n", false, false},
		{"neither", false, false, "enabled\n", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statFile = func(path string) (os.FileInfo, error) {
				switch path {
				case nvHostengineBinary:
					if tc.hostengine {
						return nil, nil
					}
				case dcgmInitBinary:
					if tc.dcgmInit {
						return nil, nil
					}
				}
				return nil, os.ErrNotExist
			}
			restore := stubExec(tc.serviceState)
			defer restore()
			stubbed := execCommand
			var gotCommand []string
			execCommand = func(name string, args ...string) *exec.Cmd {
				gotCommand = append([]string{name}, args...)
				return stubbed(name, args...)
			}

			assert.Equal(t, tc.want, detectDcgm())
			if tc.wantsExec {
				assert.Equal(t, []string{"systemctl", "is-enabled", "dcgm-init.service"}, gotCommand)
			} else {
				assert.Empty(t, gotCommand, "service state must not be queried when a binary is missing")
			}
		})
	}
}

func TestDetectDcgmLogsDecision(t *testing.T) {
	oldStatFile := statFile
	oldLogger := seelog.Current
	defer func() {
		statFile = oldStatFile
		seelog.ReplaceLogger(oldLogger)
	}()

	cases := []struct {
		name         string
		hostengine   bool
		dcgmInit     bool
		serviceState string
		wantInLog    []string
	}{
		{"usable", true, true, "enabled\n", []string{"DCGM usable for GPU health"}},
		{"dcgm-init missing", true, false, "enabled\n",
			[]string{"DCGM not usable for GPU health", nvHostengineBinary + " installed=true", dcgmInitBinary + " installed=false"}},
		{"nv-hostengine missing", false, true, "enabled\n",
			[]string{"DCGM not usable for GPU health", nvHostengineBinary + " installed=false", dcgmInitBinary + " installed=true"}},
		{"service disabled", true, true, "disabled\n",
			[]string{"DCGM not usable for GPU health", "dcgm-init.service is not enabled", `systemctl is-enabled: "disabled"`}},
		{"service masked", true, true, "masked\n",
			[]string{"DCGM not usable for GPU health", `systemctl is-enabled: "masked"`}},
		{"systemctl printed nothing", true, true, "",
			[]string{"DCGM not usable for GPU health", `systemctl is-enabled: ""`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger, err := seelog.LoggerFromWriterWithMinLevelAndFormat(&buf, seelog.InfoLvl, "%LEVEL %Msg")
			assert.NoError(t, err)
			seelog.ReplaceLogger(logger)

			statFile = func(path string) (os.FileInfo, error) {
				if (path == nvHostengineBinary && tc.hostengine) || (path == dcgmInitBinary && tc.dcgmInit) {
					return nil, nil
				}
				return nil, os.ErrNotExist
			}
			restore := stubExec(tc.serviceState)
			defer restore()

			detectDcgm()
			logger.Flush()
			for _, want := range tc.wantInLog {
				assert.Contains(t, buf.String(), want)
			}
			assert.Contains(t, buf.String(), "INFO ", "the decision must be logged at Info")
		})
	}
}

func TestIsServiceEnabledReportsState(t *testing.T) {
	cases := []struct {
		out         string
		wantEnabled bool
		wantState   string
	}{
		{"enabled\n", true, "enabled"},
		{"enabled-runtime\n", true, "enabled-runtime"},
		{"disabled\n", false, "disabled"},
		{"masked\n", false, "masked"},
		{"static\n", false, "static"},
		{"", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.out, func(t *testing.T) {
			restore := stubExec(tc.out)
			defer restore()
			enabled, state := isServiceEnabled("some.service")
			assert.Equal(t, tc.wantEnabled, enabled)
			assert.Equal(t, tc.wantState, state)
		})
	}
}

func TestDetectMpsServiceEnabled(t *testing.T) {
	cases := []struct {
		out  string
		want bool
	}{
		{"enabled\n", true},
		{"enabled-runtime\n", true},
		{"disabled\n", false},
		{"static\n", false},
		{"", false}, // unit not found: no output
	}
	for _, tc := range cases {
		t.Run(tc.out, func(t *testing.T) {
			restore := stubExec(tc.out)
			defer restore()
			assert.Equal(t, tc.want, detectMpsServiceEnabled())
		})
	}
}

func TestDetectVGPU(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// A regular passthrough/bare-metal GPU is not a vGPU.
	notVGPU := mock_gpu.NewMockGPUDevice(ctrl)
	notVGPU.EXPECT().GetVirtualizationMode().Return(nvml.GPU_VIRTUALIZATION_MODE_NONE, nvml.SUCCESS)
	assert.False(t, detectVGPU(notVGPU))

	// A vGPU slice must be detected so MPS is gated off.
	isVGPU := mock_gpu.NewMockGPUDevice(ctrl)
	isVGPU.EXPECT().GetVirtualizationMode().Return(nvml.GPU_VIRTUALIZATION_MODE_VGPU, nvml.SUCCESS)
	assert.True(t, detectVGPU(isVGPU))

	// An NVML error must fail open (false) so a flaky probe never strips MPS.
	errDevice := mock_gpu.NewMockGPUDevice(ctrl)
	errDevice.EXPECT().GetVirtualizationMode().Return(nvml.GPU_VIRTUALIZATION_MODE_NONE, nvml.ERROR_UNKNOWN)
	assert.False(t, detectVGPU(errDevice))
}
