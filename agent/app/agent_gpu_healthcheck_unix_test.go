//go:build linux && unit
// +build linux,unit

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

package app

import (
	"bytes"
	"testing"

	mock_dockerapi "github.com/aws/amazon-ecs-agent/agent/dockerclient/dockerapi/mocks"
	"github.com/aws/amazon-ecs-agent/agent/gpu"
	"github.com/aws/amazon-ecs-agent/agent/taskresource"
	"github.com/aws/amazon-ecs-agent/ecs-agent/doctor"
	"github.com/aws/amazon-ecs-agent/ecs-agent/tcs/model/ecstcs"
	"github.com/cihub/seelog"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// acceleratedComputeChecks counts the ACCELERATED_COMPUTE healthchecks registered with the doctor.
func acceleratedComputeChecks(doc *doctor.Doctor) int {
	count := 0
	for _, hc := range *doc.GetHealthchecks() {
		if hc.GetHealthcheckType() == ecstcs.InstanceHealthCheckTypeAcceleratedCompute {
			count++
		}
	}
	return count
}

// TestNewDoctorGPUHealthcheckRegistration asserts that the GPU (DCGM) health check is
// registered only when GPU support is enabled and ecs-init found DCGM and dcgm-init on
// the host (the DcgmEnabled fact in the GPU info file), and that it coexists with the
// MPS check, which reports the same ACCELERATED_COMPUTE type.
func TestNewDoctorGPUHealthcheckRegistration(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// newManager returns a GPU manager with the DcgmEnabled fact. When mpsCapable is
	// set it also has a GPU with memory and the MPS binary and service, so the MPS
	// check registers too.
	newManager := func(dcgmEnabled, mpsCapable bool) *gpu.NvidiaGPUManager {
		m := &gpu.NvidiaGPUManager{DcgmEnabled: dcgmEnabled}
		if mpsCapable {
			m.MpsControlBinaryPresent = true
			m.MpsServiceEnabled = true
			m.SetGPUIDs([]string{"gpu-0"})
			m.SetGPUMemoryMiB(map[string]uint64{"gpu-0": 22563})
			m.SetDevices()
		}
		return m
	}

	testCases := []struct {
		name              string
		gpuSupportEnabled bool
		mgr               *gpu.NvidiaGPUManager // nil means no GPU manager on the instance
		expectedChecks    int                   // ACCELERATED_COMPUTE checks expected
	}{
		{"GPU support and DCGM enabled registers the GPU check", true, newManager(true, false), 1},
		{"GPU support but DCGM not enabled skips the GPU check", true, newManager(false, false), 0},
		{"GPU support but no GPU manager skips the GPU check", true, nil, 0},
		{"GPU support disabled never registers the GPU check", false, newManager(true, false), 0},
		{"DCGM enabled on an MPS-capable host registers both checks", true, newManager(true, true), 2},
		{"DCGM not enabled on an MPS-capable host leaves only the MPS check", true, newManager(false, true), 1},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := getTestConfig()
			cfg.GPUSupportEnabled = tc.gpuSupportEnabled
			// NvidiaGPUManager is an interface, so a typed-nil pointer would read as a
			// non-nil interface; leave the field unset to model "no GPU manager".
			rf := &taskresource.ResourceFields{}
			if tc.mgr != nil {
				rf.NvidiaGPUManager = tc.mgr
			}
			agent := &ecsAgent{
				cfg:            &cfg,
				dockerClient:   mock_dockerapi.NewMockDockerClient(ctrl),
				resourceFields: rf,
			}

			doc, err := agent.newDoctorWithHealthchecks("cluster", "container-instance-arn")
			require.NoError(t, err)
			assert.Equal(t, tc.expectedChecks, acceleratedComputeChecks(doc))
		})
	}
}

// TestDcgmEnabledGuards covers the cases where there is no GPU manager to ask, such as a
// host without GPU support: the gate must read false instead of dereferencing nil.
func TestDcgmEnabledGuards(t *testing.T) {
	assert.False(t, (&ecsAgent{}).dcgmEnabled(), "no resource fields")
	assert.False(t, (&ecsAgent{resourceFields: &taskresource.ResourceFields{}}).dcgmEnabled(), "no GPU manager")
	assert.True(t, (&ecsAgent{resourceFields: &taskresource.ResourceFields{
		NvidiaGPUManager: &gpu.NvidiaGPUManager{DcgmEnabled: true},
	}}).dcgmEnabled(), "manager reports DCGM enabled")
}

// TestNewDoctorGPUHealthcheckWithoutResourceFields builds the doctor on an agent that has
// GPU support enabled but no resource fields at all; it must not panic or register the check.
func TestNewDoctorGPUHealthcheckWithoutResourceFields(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	cfg := getTestConfig()
	cfg.GPUSupportEnabled = true
	agent := &ecsAgent{cfg: &cfg, dockerClient: mock_dockerapi.NewMockDockerClient(ctrl)}

	doc, err := agent.newDoctorWithHealthchecks("cluster", "container-instance-arn")
	require.NoError(t, err)
	assert.Equal(t, 0, acceleratedComputeChecks(doc))
}

// TestNewDoctorLogsWhyGPUHealthcheckIsSkipped checks the Info line operators rely on to learn
// why a GPU host has no GPU health check, and that nothing is logged when the check is registered
// or GPU support is off.
func TestNewDoctorLogsWhyGPUHealthcheckIsSkipped(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	oldLogger := seelog.Current
	defer seelog.ReplaceLogger(oldLogger)

	cases := []struct {
		name              string
		gpuSupportEnabled bool
		dcgmEnabled       bool
		wantLogged        bool
	}{
		{"GPU support on, DCGM not enabled", true, false, true},
		{"GPU support on, DCGM enabled", true, true, false},
		{"GPU support off", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger, err := seelog.LoggerFromWriterWithMinLevelAndFormat(&buf, seelog.InfoLvl, "%LEVEL %Msg")
			require.NoError(t, err)
			seelog.ReplaceLogger(logger)

			cfg := getTestConfig()
			cfg.GPUSupportEnabled = tc.gpuSupportEnabled
			agent := &ecsAgent{
				cfg:          &cfg,
				dockerClient: mock_dockerapi.NewMockDockerClient(ctrl),
				resourceFields: &taskresource.ResourceFields{
					NvidiaGPUManager: &gpu.NvidiaGPUManager{DcgmEnabled: tc.dcgmEnabled},
				},
			}
			_, err = agent.newDoctorWithHealthchecks("cluster", "container-instance-arn")
			require.NoError(t, err)
			logger.Flush()

			if tc.wantLogged {
				assert.Contains(t, buf.String(), "INFO GPU health check not registered: ecs-init did not report DCGM as enabled")
			} else {
				assert.NotContains(t, buf.String(), "GPU health check not registered")
			}
		})
	}
}
