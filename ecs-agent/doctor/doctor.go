// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//      http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

package doctor

import (
	"sync"
	"time"

	"github.com/pkg/errors"

	"github.com/aws/amazon-ecs-agent/ecs-agent/logger"
	"github.com/aws/amazon-ecs-agent/ecs-agent/tcs/model/ecstcs"
)

var (
	// EmptyHealthcheckError indicates an error when there are no healthcheck metrics to report.
	EmptyHealthcheckError = errors.New("No instance healthcheck status metrics to report")
)

// Doctor manages and runs health checks for the container instance.
type Doctor struct {
	healthchecks         []Healthcheck
	lock                 sync.RWMutex
	cluster              string
	containerInstanceArn string
	statusReported       bool

	// mergedStatusByType remembers, for each type reported by more than one
	// healthcheck, the merged status last reported and when it changed. It lives on
	// the doctor, which outlives TCS connections, so a reconnect does not reset it.
	// It has its own lock so publishing never waits for healthchecks that are running.
	mergedStatusLock   sync.Mutex
	mergedStatusByType map[string]mergedStatus
}

// mergedStatus is the merged status last reported for a type shared by several
// healthchecks, and when it started: the latest status change among the type's
// healthchecks at the time the merged status changed.
type mergedStatus struct {
	status       string
	statusChange time.Time
}

// NewDoctor creates a new Doctor instance with the provided health checks.
func NewDoctor(healthchecks []Healthcheck, cluster string, containerInstanceArn string) (*Doctor, error) {
	newDoctor := &Doctor{
		healthchecks:         []Healthcheck{},
		cluster:              cluster,
		containerInstanceArn: containerInstanceArn,
		statusReported:       false,
	}
	for _, hc := range healthchecks {
		newDoctor.AddHealthcheck(hc)
	}
	return newDoctor, nil
}

// GetCluster returns the cluster that was provided to the doctor while being initialized.
func (doc *Doctor) GetCluster() string {
	doc.lock.RLock()
	defer doc.lock.RUnlock()

	return doc.cluster
}

// GetContainerInstanceArn returns the container instance ARN that was provided to the doctor while being initialized.
func (doc *Doctor) GetContainerInstanceArn() string {
	doc.lock.RLock()
	defer doc.lock.RUnlock()

	return doc.containerInstanceArn
}

// SetStatusReported tells the doctor that we have already reported the current status of the healthchecks to the backend.
func (doc *Doctor) SetStatusReported(statusReported bool) {
	doc.lock.Lock()
	defer doc.lock.Unlock()

	doc.statusReported = statusReported
}

// HasStatusBeenReported returns whether we have already sent the current state of the healthchecks to the backend or not.
func (doc *Doctor) HasStatusBeenReported() bool {
	doc.lock.RLock()
	defer doc.lock.RUnlock()

	return doc.statusReported
}

// AddHealthcheck adds a healthcheck to the list of healthchecks that the doctor will run every time doctor.RunHealthchecks() is called.
func (doc *Doctor) AddHealthcheck(healthcheck Healthcheck) {
	doc.lock.Lock()
	defer doc.lock.Unlock()
	doc.healthchecks = append(doc.healthchecks, healthcheck)
}

// RunHealthchecks runs every healthcheck that the doctor knows about and returns a cumulative result; true if they all pass, false otherwise.
func (doc *Doctor) RunHealthchecks() bool {
	doc.lock.Lock()
	defer doc.lock.Unlock()
	allChecksResult := []ecstcs.InstanceHealthCheckStatus{}

	for _, healthcheck := range doc.healthchecks {
		res := healthcheck.RunCheck()
		logger.Debug("Ran instance health check", logger.Fields{
			"instanceHealthcheckType":   healthcheck.GetHealthcheckType(),
			"instanceHealthCheckResult": res,
		})
		allChecksResult = append(allChecksResult, res)
	}

	doc.statusReported = false
	return doc.allRight(allChecksResult)
}

// GetHealthchecks returns a copy of list of healthchecks that the doctor is holding internally.
func (doc *Doctor) GetHealthchecks() *[]Healthcheck {
	doc.lock.RLock()
	defer doc.lock.RUnlock()

	healthcheckCopy := make([]Healthcheck, len(doc.healthchecks))
	copy(healthcheckCopy, doc.healthchecks)
	return &healthcheckCopy
}

// MergedStatusChange returns when the merged status of a type shared by several
// healthchecks started. While status is the one reported last time for the type, the
// stored time is kept. When status differs, or nothing was stored yet, latestChange
// (the latest status change among the type's healthchecks) is stored and returned.
func (doc *Doctor) MergedStatusChange(healthcheckType, status string, latestChange time.Time) time.Time {
	doc.mergedStatusLock.Lock()
	defer doc.mergedStatusLock.Unlock()

	if doc.mergedStatusByType == nil {
		doc.mergedStatusByType = make(map[string]mergedStatus)
	}
	merged, reported := doc.mergedStatusByType[healthcheckType]
	if !reported || merged.status != status {
		merged = mergedStatus{status: status, statusChange: latestChange}
		doc.mergedStatusByType[healthcheckType] = merged
	}
	return merged.statusChange
}

func (doc *Doctor) allRight(checksResult []ecstcs.InstanceHealthCheckStatus) bool {
	overallResult := true
	for _, checkResult := range checksResult {
		overallResult = overallResult && checkResult.Ok()
	}
	return overallResult
}
