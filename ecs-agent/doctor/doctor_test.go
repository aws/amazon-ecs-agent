//go:build unit
// +build unit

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

package doctor

import (
	"testing"
	"time"

	"github.com/aws/amazon-ecs-agent/ecs-agent/tcs/model/ecstcs"
	"github.com/stretchr/testify/assert"
)

const (
	TEST_CLUSTER      = "test-cluster"
	TEST_INSTANCE_ARN = "test-instance-arn"
)

type trueHealthcheck struct{}

func (tc *trueHealthcheck) RunCheck() ecstcs.InstanceHealthCheckStatus {
	return ecstcs.InstanceHealthCheckStatusOk
}
func (tc *trueHealthcheck) SetHealthcheckStatus(status ecstcs.InstanceHealthCheckStatus, reason string) {
}
func (tc *trueHealthcheck) GetHealthcheckType() string {
	return ecstcs.InstanceHealthCheckTypeAgent
}
func (tc *trueHealthcheck) GetHealthcheckStatus() ecstcs.InstanceHealthCheckStatus {
	return ecstcs.InstanceHealthCheckStatusInitializing
}
func (tc *trueHealthcheck) GetLastHealthcheckStatus() ecstcs.InstanceHealthCheckStatus {
	return ecstcs.InstanceHealthCheckStatusInitializing
}
func (tc *trueHealthcheck) GetHealthcheckTime() time.Time {
	return time.Date(1974, time.May, 19, 1, 2, 3, 4, time.UTC)
}
func (tc *trueHealthcheck) GetStatusChangeTime() time.Time {
	return time.Date(1974, time.May, 19, 1, 2, 3, 4, time.UTC)
}
func (tc *trueHealthcheck) GetLastHealthcheckTime() time.Time {
	return time.Date(1974, time.May, 19, 1, 2, 3, 4, time.UTC)
}
func (tc *trueHealthcheck) GetStatusReason() string {
	return ""
}

type falseHealthcheck struct{}

func (fc *falseHealthcheck) RunCheck() ecstcs.InstanceHealthCheckStatus {
	return ecstcs.InstanceHealthCheckStatusImpaired
}
func (fc *falseHealthcheck) SetHealthcheckStatus(status ecstcs.InstanceHealthCheckStatus, reason string) {
}
func (fc *falseHealthcheck) GetHealthcheckType() string {
	return ecstcs.InstanceHealthCheckTypeAgent
}
func (fc *falseHealthcheck) GetHealthcheckStatus() ecstcs.InstanceHealthCheckStatus {
	return ecstcs.InstanceHealthCheckStatusInitializing
}
func (fc *falseHealthcheck) GetLastHealthcheckStatus() ecstcs.InstanceHealthCheckStatus {
	return ecstcs.InstanceHealthCheckStatusInitializing
}
func (fc *falseHealthcheck) GetHealthcheckTime() time.Time {
	return time.Date(1974, time.May, 19, 1, 2, 3, 4, time.UTC)
}
func (fc *falseHealthcheck) GetStatusChangeTime() time.Time {
	return time.Date(1974, time.May, 19, 1, 2, 3, 4, time.UTC)
}
func (fc *falseHealthcheck) GetLastHealthcheckTime() time.Time {
	return time.Date(1974, time.May, 19, 1, 2, 3, 4, time.UTC)
}
func (fc *falseHealthcheck) GetStatusReason() string {
	return ""
}

func TestNewDoctor(t *testing.T) {
	trueCheck := &trueHealthcheck{}
	falseCheck := &falseHealthcheck{}
	healthchecks := []Healthcheck{trueCheck, falseCheck}
	newDoctor, _ := NewDoctor(healthchecks, TEST_CLUSTER, TEST_INSTANCE_ARN)
	assert.Len(t, newDoctor.healthchecks, 2)
}

func TestAddHealthcheck(t *testing.T) {
	newDoctor := Doctor{}
	assert.Len(t, newDoctor.healthchecks, 0)
	newTestHealthcheck := &trueHealthcheck{}
	newDoctor.AddHealthcheck(newTestHealthcheck)
	assert.Len(t, newDoctor.healthchecks, 1)
}

func TestGetCluster(t *testing.T) {
	clusterName := "test-cluster"
	newDoctor := Doctor{cluster: clusterName}
	assert.Equal(t, clusterName, newDoctor.GetCluster())
}

func TestGetContainerInstanceArn(t *testing.T) {
	containerInstanceArn := "this:is:a:test:container:instance:arn"
	newDoctor := Doctor{containerInstanceArn: containerInstanceArn}
	assert.Equal(t, containerInstanceArn, newDoctor.GetContainerInstanceArn())
}

func TestSetStatusReported(t *testing.T) {
	newDoctor := Doctor{}
	assert.Equal(t, false, newDoctor.HasStatusBeenReported())
	newDoctor.SetStatusReported(true)
	assert.Equal(t, true, newDoctor.HasStatusBeenReported())
}

func TestRunHealthchecks(t *testing.T) {
	trueCheck := &trueHealthcheck{}
	falseCheck := &falseHealthcheck{}

	testcases := []struct {
		name           string
		checks         []Healthcheck
		expectedResult bool
	}{
		{
			name:           "empty checks",
			checks:         []Healthcheck{},
			expectedResult: true,
		},
		{
			name:           "all true checks",
			checks:         []Healthcheck{trueCheck},
			expectedResult: true,
		},
		{
			name:           "all false checks",
			checks:         []Healthcheck{falseCheck},
			expectedResult: false,
		},
		{
			name:           "mixed checks",
			checks:         []Healthcheck{trueCheck, falseCheck},
			expectedResult: false,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			newDoctor, _ := NewDoctor(tc.checks, TEST_CLUSTER, TEST_INSTANCE_ARN)
			overallResult := newDoctor.RunHealthchecks()
			assert.Equal(t, tc.expectedResult, overallResult)
		})
	}
}

func TestGetHealthchecks(t *testing.T) {
	trueCheck := &trueHealthcheck{}
	falseCheck := &falseHealthcheck{}

	newDoctor := Doctor{healthchecks: []Healthcheck{trueCheck, trueCheck}}
	gottenChecks := newDoctor.GetHealthchecks()
	assert.Len(t, *gottenChecks, 2)

	regottenChecks := newDoctor.GetHealthchecks()
	(*regottenChecks)[1] = falseCheck
	assert.NotEqual(t, (*gottenChecks)[1], (*regottenChecks)[1])
}

func TestAllRight(t *testing.T) {
	testcases := []struct {
		name             string
		testChecksResult []ecstcs.InstanceHealthCheckStatus
		expectedResult   bool
	}{
		{
			name:             "empty checks",
			testChecksResult: []ecstcs.InstanceHealthCheckStatus{},
			expectedResult:   true,
		},
		{
			name:             "all true checks",
			testChecksResult: []ecstcs.InstanceHealthCheckStatus{ecstcs.InstanceHealthCheckStatusOk, ecstcs.InstanceHealthCheckStatusOk},
			expectedResult:   true,
		},
		{
			name:             "all false checks",
			testChecksResult: []ecstcs.InstanceHealthCheckStatus{ecstcs.InstanceHealthCheckStatusImpaired, ecstcs.InstanceHealthCheckStatusImpaired},
			expectedResult:   false,
		},
		{
			name:             "mixed checks",
			testChecksResult: []ecstcs.InstanceHealthCheckStatus{ecstcs.InstanceHealthCheckStatusOk, ecstcs.InstanceHealthCheckStatusImpaired},
			expectedResult:   false,
		},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			newDoctor := Doctor{}
			overallResult := newDoctor.allRight(tc.testChecksResult)
			assert.Equal(t, tc.expectedResult, overallResult)
		})
	}
}

// TestMergedStatusChange covers how the doctor remembers when a shared type's merged
// status started: the stored time is kept while the status repeats, replaced when it
// changes, and kept per type.
func TestMergedStatusChange(t *testing.T) {
	boot := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return boot.Add(time.Duration(minutes) * time.Minute) }
	ac := ecstcs.InstanceHealthCheckTypeAcceleratedCompute
	other := ecstcs.InstanceHealthCheckTypeEBSDaemon

	newDoctor, err := NewDoctor(nil, "cluster", "container-instance")
	assert.NoError(t, err)

	steps := []struct {
		name            string
		healthcheckType string
		status          string
		latestChange    time.Time
		want            time.Time
	}{
		{"first report stores the latest change", ac, "OK", at(0), at(0)},
		{"a new status stores the latest change", ac, "IMPAIRED", at(5), at(5)},
		{"the same status keeps the stored time", ac, "IMPAIRED", at(9), at(5)},
		{"another type is tracked separately", other, "IMPAIRED", at(9), at(9)},
		{"the first type is unaffected by the other", ac, "IMPAIRED", at(10), at(5)},
		{"a changed status replaces the stored time", ac, "OK", at(11), at(11)},
	}
	for _, step := range steps {
		got := newDoctor.MergedStatusChange(step.healthcheckType, step.status, step.latestChange)
		assert.Equal(t, step.want, got, step.name)
	}

	// A zero-value Doctor works too.
	var zero Doctor
	assert.Equal(t, at(3), zero.MergedStatusChange(ac, "OK", at(3)))
}
