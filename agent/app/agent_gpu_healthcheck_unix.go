//go:build linux
// +build linux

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

// dcgmEnabled reports whether ecs-init found the DCGM host engine and dcgm-init installed
// on the host with dcgm-init.service set to start on boot, from the fact it saved in the GPU
// info file. It is false when there is no GPU manager or no info file, so the check stays off
// rather than reporting INSUFFICIENT_DATA forever.
func (agent *ecsAgent) dcgmEnabled() bool {
	if agent.resourceFields == nil || agent.resourceFields.NvidiaGPUManager == nil {
		return false
	}
	return agent.resourceFields.NvidiaGPUManager.GetDcgmEnabled()
}
