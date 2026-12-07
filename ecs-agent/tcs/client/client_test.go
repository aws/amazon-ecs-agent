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

// Package tcsclient wraps the generated aws-sdk-go client to provide marshalling
// and unmarshalling of data over a websocket connection in the format expected
// by TCS. It allows for bidirectional communication and acts as both a
// client-and-server in terms of requests, but only as a client in terms of
// connecting.

package tcsclient

import (
	"context"
	"fmt"
	"math/rand"
	"strconv"
	"testing"
	"time"

	"github.com/aws/amazon-ecs-agent/ecs-agent/doctor"
	"github.com/aws/amazon-ecs-agent/ecs-agent/metrics"
	"github.com/aws/amazon-ecs-agent/ecs-agent/tcs/model/ecstcs"
	"github.com/aws/amazon-ecs-agent/ecs-agent/utils"
	"github.com/aws/amazon-ecs-agent/ecs-agent/wsclient"
	mock_wsconn "github.com/aws/amazon-ecs-agent/ecs-agent/wsclient/wsconn/mock"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testPublishMetricsInterval                                = 1 * time.Second
	testMessageId                                             = "testMessageId"
	testCluster                                               = "default"
	testContainerInstance                                     = "containerInstance"
	rwTimeout                                                 = time.Second
	testPublishMetricRequestSizeLimitSC                       = 1024
	testPublishMetricRequestSizeLimitNonSC                    = 230
	testPublishMetricRequestSizeLimitNonSCWithInstanceMetrics = 300
	testTelemetryChannelDefaultBufferSize                     = 10
	testIncludeScStats                                        = true
	testNotIncludeScStats                                     = false
	testNotIncludeGPUStats                                    = false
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

// typedHealthcheck is a healthcheck with a configurable type, status and reason, used to
// exercise how checks that share a type are merged.
type typedHealthcheck struct {
	healthcheckType string
	status          ecstcs.InstanceHealthCheckStatus
	reason          string
	updated         time.Time
	// statusChange is when the status last changed; it defaults to updated.
	statusChange time.Time
}

func (h *typedHealthcheck) RunCheck() ecstcs.InstanceHealthCheckStatus { return h.status }
func (h *typedHealthcheck) SetHealthcheckStatus(status ecstcs.InstanceHealthCheckStatus, reason string) {
}
func (h *typedHealthcheck) GetHealthcheckType() string { return h.healthcheckType }
func (h *typedHealthcheck) GetHealthcheckStatus() ecstcs.InstanceHealthCheckStatus {
	return h.status
}
func (h *typedHealthcheck) GetLastHealthcheckStatus() ecstcs.InstanceHealthCheckStatus {
	return h.status
}
func (h *typedHealthcheck) GetHealthcheckTime() time.Time { return h.updated }
func (h *typedHealthcheck) GetStatusChangeTime() time.Time {
	if !h.statusChange.IsZero() {
		return h.statusChange
	}
	return h.updated
}
func (h *typedHealthcheck) GetLastHealthcheckTime() time.Time { return h.updated }
func (h *typedHealthcheck) GetStatusReason() string           { return h.reason }

type falseHealthcheck struct{}

func (fc *falseHealthcheck) RunCheck() ecstcs.InstanceHealthCheckStatus {
	return ecstcs.InstanceHealthCheckStatusImpaired
}
func (fc *falseHealthcheck) SetHealthcheckStatus(status ecstcs.InstanceHealthCheckStatus, reason string) {
}
func (fc *falseHealthcheck) GetHealthcheckType() string {
	return ecstcs.InstanceHealthCheckTypeEBSDaemon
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
	return "probe failed"
}

var testCreds = credentials.NewStaticCredentialsProvider("test-id", "test-secret", "test-token")

var emptyDoctor, _ = doctor.NewDoctor([]doctor.Healthcheck{}, "test-cluster", "this:is:an:instance:arn")

type mockStatsSource struct{}

func (*mockStatsSource) GetInstanceMetrics(includeServiceConnectStats bool, includeGPUMetrics bool) (*ecstcs.MetricsMetadata, []*ecstcs.TaskMetric, *ecstcs.InstanceMetrics, error) {
	return nil, nil, nil, fmt.Errorf("uninitialized")
}

func (*mockStatsSource) GetTaskHealthMetrics() (*ecstcs.HealthMetadata, []*ecstcs.TaskHealth, error) {
	return nil, nil, nil
}

func (*mockStatsSource) GetPublishServiceConnectTickerInterval() int32 {
	return 0
}

func (*mockStatsSource) SetPublishServiceConnectTickerInterval(counter int32) {
	return
}

func (*mockStatsSource) GetPublishMetricsTicker() *time.Ticker {
	return time.NewTicker(DefaultContainerMetricsPublishInterval)
}

type emptyStatsSource struct{}

func (*emptyStatsSource) GetInstanceMetrics(includeServiceConnectStats bool, includeGPUMetrics bool) (*ecstcs.MetricsMetadata, []*ecstcs.TaskMetric, *ecstcs.InstanceMetrics, error) {
	return nil, nil, nil, fmt.Errorf("empty stats")
}

func (*emptyStatsSource) GetTaskHealthMetrics() (*ecstcs.HealthMetadata, []*ecstcs.TaskHealth, error) {
	return nil, nil, nil
}

func (*emptyStatsSource) GetPublishServiceConnectTickerInterval() int32 {
	return 0
}

func (*emptyStatsSource) SetPublishServiceConnectTickerInterval(counter int32) {
	return
}

func (*emptyStatsSource) GetPublishMetricsTicker() *time.Ticker {
	return time.NewTicker(DefaultContainerMetricsPublishInterval)
}

type idleStatsSource struct{}

func (*idleStatsSource) GetInstanceMetrics(includeServiceConnectStats bool, includeGPUMetrics bool) (*ecstcs.MetricsMetadata, []*ecstcs.TaskMetric, *ecstcs.InstanceMetrics, error) {
	metadata := &ecstcs.MetricsMetadata{
		Cluster:           aws.String(testCluster),
		ContainerInstance: aws.String(testContainerInstance),
		Idle:              aws.Bool(true),
		MessageId:         aws.String(testMessageId),
	}
	return metadata, []*ecstcs.TaskMetric{}, nil, nil
}

func (*idleStatsSource) GetTaskHealthMetrics() (*ecstcs.HealthMetadata, []*ecstcs.TaskHealth, error) {
	return nil, nil, nil
}

func (*idleStatsSource) GetPublishServiceConnectTickerInterval() int32 {
	return 0
}

func (*idleStatsSource) SetPublishServiceConnectTickerInterval(counter int32) {
	return
}

func (*idleStatsSource) GetPublishMetricsTicker() *time.Ticker {
	return time.NewTicker(DefaultContainerMetricsPublishInterval)
}

type nonIdleStatsSource struct {
	numTasks int
}

func (engine *nonIdleStatsSource) GetInstanceMetrics(includeServiceConnectStats bool, includeGPUMetrics bool) (*ecstcs.MetricsMetadata, []*ecstcs.TaskMetric, *ecstcs.InstanceMetrics, error) {
	metadata := &ecstcs.MetricsMetadata{
		Cluster:           aws.String(testCluster),
		ContainerInstance: aws.String(testContainerInstance),
		Idle:              aws.Bool(false),
		MessageId:         aws.String(testMessageId),
	}
	var taskMetrics []*ecstcs.TaskMetric
	var i int64
	for i = 0; int(i) < engine.numTasks; i++ {
		taskArn := "task/" + strconv.FormatInt(i, 10)
		taskMetrics = append(taskMetrics, &ecstcs.TaskMetric{TaskArn: &taskArn})
	}
	return metadata, taskMetrics, nil, nil
}

func (*nonIdleStatsSource) GetTaskHealthMetrics() (*ecstcs.HealthMetadata, []*ecstcs.TaskHealth, error) {
	return nil, nil, nil
}

func (*nonIdleStatsSource) GetPublishServiceConnectTickerInterval() int32 {
	return 0
}

func (*nonIdleStatsSource) SetPublishServiceConnectTickerInterval(counter int32) {
	return
}

func (*nonIdleStatsSource) GetPublishMetricsTicker() *time.Ticker {
	return time.NewTicker(DefaultContainerMetricsPublishInterval)
}

func newNonIdleStatsSource(numTasks int) *nonIdleStatsSource {
	return &nonIdleStatsSource{numTasks: numTasks}
}

type serviceConnectStatsSource struct {
	numTasks int
}

func (engine *serviceConnectStatsSource) GetInstanceMetrics(includeServiceConnectStats bool, includeGPUMetrics bool) (*ecstcs.MetricsMetadata, []*ecstcs.TaskMetric, *ecstcs.InstanceMetrics, error) {
	metadata := &ecstcs.MetricsMetadata{
		Cluster:           aws.String(testCluster),
		ContainerInstance: aws.String(testContainerInstance),
		Idle:              aws.Bool(false),
		MessageId:         aws.String(testMessageId),
	}
	var taskMetrics []*ecstcs.TaskMetric
	var i int64
	var fval float64
	fval = rand.Float64()
	var ival int64
	ival = rand.Int63n(10)
	for i = 0; int(i) < engine.numTasks; i++ {
		taskArn := "task/" + strconv.FormatInt(i, 10)
		taskMetric := ecstcs.TaskMetric{
			TaskArn: &taskArn,
			ContainerMetrics: []*ecstcs.ContainerMetric{
				{
					CpuStatsSet: &ecstcs.CWStatsSet{
						Max:         &fval,
						Min:         &fval,
						SampleCount: &ival,
						Sum:         &fval,
					},
					MemoryStatsSet: &ecstcs.CWStatsSet{
						Max:         &fval,
						Min:         &fval,
						SampleCount: &ival,
						Sum:         &fval,
					},
				},
			},
		}
		if includeServiceConnectStats {
			var serviceConnectMetrics []*ecstcs.GeneralMetricsWrapper
			var generalMetrics []*ecstcs.GeneralMetric
			metricType := "2"
			dimensionKey := "ClusterName"
			dimentsionValue := "TestClusterName"
			metricName := "HTTPCode_Target_2XX_Count"
			metricValue := 3.0
			var metricCount int64 = 1

			// generate a task metric with size more than testPublishMetricRequestSizeLimitSC i.e 1kB
			generalMetric := ecstcs.GeneralMetric{
				MetricName:   &metricName,
				MetricValues: []*float64{&metricValue},
				MetricCounts: []*int64{&metricCount},
			}
			generalMetrics = append(generalMetrics, &generalMetric)
			generalMetrics = append(generalMetrics, &generalMetric)
			generalMetrics = append(generalMetrics, &generalMetric)
			generalMetrics = append(generalMetrics, &generalMetric)
			generalMetricsWrapper := ecstcs.GeneralMetricsWrapper{
				MetricType: &metricType,
				Dimensions: []*ecstcs.Dimension{
					{
						Key:   &dimensionKey,
						Value: &dimentsionValue,
					},
				},
				GeneralMetrics: generalMetrics,
			}
			serviceConnectMetrics = append(serviceConnectMetrics, &generalMetricsWrapper)
			serviceConnectMetrics = append(serviceConnectMetrics, &generalMetricsWrapper)
			taskMetric.ServiceConnectMetricsWrapper = serviceConnectMetrics
		}
		taskMetrics = append(taskMetrics, &taskMetric)
	}
	return metadata, taskMetrics, nil, nil
}

func (*serviceConnectStatsSource) GetTaskHealthMetrics() (*ecstcs.HealthMetadata, []*ecstcs.TaskHealth, error) {
	return nil, nil, nil
}

func (*serviceConnectStatsSource) GetPublishServiceConnectTickerInterval() int32 {
	return 0
}

func (*serviceConnectStatsSource) SetPublishServiceConnectTickerInterval(counter int32) {
	return
}

func (*serviceConnectStatsSource) GetPublishMetricsTicker() *time.Ticker {
	return time.NewTicker(DefaultContainerMetricsPublishInterval)
}

func newServiceConnectStatsSource(numTasks int) *serviceConnectStatsSource {
	return &serviceConnectStatsSource{numTasks: numTasks}
}

// testInstanceGPUPayload returns an instance-level GPU GeneralMetricsPayload
// shaped like the one the stats engine produces (InstanceGPULimit and
// InstanceGPUUsageTotal), so batching tests can assert it rides on the first
// request only.
func testInstanceGPUPayload() []*ecstcs.GeneralMetricsWrapper {
	return []*ecstcs.GeneralMetricsWrapper{
		{
			GeneralMetrics: []*ecstcs.GeneralMetric{
				{MetricName: aws.String("InstanceGPULimit"), MetricValueLong: aws.Int64(2), Unit: aws.String("Count")},
				{MetricName: aws.String("InstanceGPUUsageTotal"), MetricValueLong: aws.Int64(1), Unit: aws.String("Count")},
			},
		},
	}
}

type nonIdleInstanceMetricsStatsSource struct {
	numTasks int
}

func (engine *nonIdleInstanceMetricsStatsSource) GetInstanceMetrics(includeServiceConnectStats bool, includeGPUMetrics bool) (*ecstcs.MetricsMetadata, []*ecstcs.TaskMetric, *ecstcs.InstanceMetrics, error) {
	metadata := &ecstcs.MetricsMetadata{
		Cluster:           aws.String(testCluster),
		ContainerInstance: aws.String(testContainerInstance),
		Idle:              aws.Bool(false),
		MessageId:         aws.String(testMessageId),
	}
	var instanceMetrics *ecstcs.InstanceMetrics
	var storageMetrics *ecstcs.InstanceStorageMetrics
	var taskMetrics []*ecstcs.TaskMetric
	var i int64
	for i = 0; int(i) < engine.numTasks; i++ {
		taskArn := "task/" + strconv.FormatInt(i, 10)
		taskMetrics = append(taskMetrics, &ecstcs.TaskMetric{TaskArn: &taskArn})
	}
	storageMetrics = &ecstcs.InstanceStorageMetrics{DataFilesystem: aws.Float64(25), RootFilesystem: aws.Float64(50)}
	instanceMetrics = &ecstcs.InstanceMetrics{
		Storage:               storageMetrics,
		GeneralMetricsPayload: testInstanceGPUPayload(),
	}
	return metadata, taskMetrics, instanceMetrics, nil
}

func (*nonIdleInstanceMetricsStatsSource) GetTaskHealthMetrics() (*ecstcs.HealthMetadata, []*ecstcs.TaskHealth, error) {
	return nil, nil, nil
}

func (*nonIdleInstanceMetricsStatsSource) GetPublishServiceConnectTickerInterval() int32 {
	return 0
}

func (*nonIdleInstanceMetricsStatsSource) SetPublishServiceConnectTickerInterval(counter int32) {
	return
}

func (*nonIdleInstanceMetricsStatsSource) GetPublishMetricsTicker() *time.Ticker {
	return time.NewTicker(DefaultContainerMetricsPublishInterval)
}

func newNonIdleInstanceMetricsStatsSource(numTasks int) *nonIdleInstanceMetricsStatsSource {
	return &nonIdleInstanceMetricsStatsSource{numTasks: numTasks}
}

func TestPayloadHandlerCalled(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)
	cs := testCS(conn, nil, nil)

	ctx, _ := context.WithCancel(context.TODO())

	// Messages should be read from the connection at least once
	conn.EXPECT().SetReadDeadline(gomock.Any()).Return(nil).MinTimes(1)
	conn.EXPECT().ReadMessage().Return(1,
		[]byte(`{"type":"AckPublishMetric","message":{}}`), nil).MinTimes(1)
	// Invoked when closing the connection
	conn.EXPECT().SetWriteDeadline(gomock.Any()).Return(nil)
	conn.EXPECT().Close()

	handledPayload := make(chan *ecstcs.AckPublishMetric)

	reqHandler := func(payload *ecstcs.AckPublishMetric) {
		handledPayload <- payload
	}
	cs.AddRequestHandler(reqHandler)

	go cs.Serve(ctx)
	defer cs.Close()

	t.Log("Waiting for handler to return payload.")
	<-handledPayload
}

func TestPublishMetricsRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)
	// Invoked when closing the connection
	conn.EXPECT().SetWriteDeadline(gomock.Any()).Return(nil).Times(2)
	conn.EXPECT().Close()
	// TODO: should use explicit values
	conn.EXPECT().WriteMessage(gomock.Any(), gomock.Any())

	cs := testCS(conn, nil, nil)
	defer cs.Close()
	err := cs.MakeRequest(&ecstcs.PublishMetricsRequest{})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMetricsToPublishMetricRequestsIdleStatsSource(t *testing.T) {
	cs := tcsClientServer{}
	statsSource := idleStatsSource{}
	metadata, taskMetrics, _, _ := statsSource.GetInstanceMetrics(testNotIncludeScStats, testNotIncludeGPUStats)
	requests, err := cs.metricsToPublishMetricRequests(ecstcs.TelemetryMessage{
		Metadata:    metadata,
		TaskMetrics: taskMetrics,
	})
	if err != nil {
		t.Fatal("Error creating publishMetricRequests: ", err)
	}
	if len(requests) != 1 {
		t.Errorf("Expected %d requests, got %d", 1, len(requests))
	}
	lastRequest := requests[0]
	if !*lastRequest.Metadata.Fin {
		t.Error("Fin not set to true in Last request")
	}
}

// TestMetricsToPublishMetricRequestsNonIdleStatsSourcePaginationWithMetricsSize checks the correct pagination behavior
// due to number of tasks
func TestMetricsToPublishMetricRequestsNonIdleStatsSourcePaginationWithTaskNumber(t *testing.T) {
	expectedRequests := 3
	// Creates 21 task metrics, which translate to 3 batches,
	// {[Task1, Task2, ...Task10], [Task11, Task12, ...Task20], [Task21]}
	numTasks := (tasksInMetricMessage * (expectedRequests - 1)) + 1
	cs := tcsClientServer{}
	statsSource := nonIdleStatsSource{
		numTasks: numTasks,
	}
	metadata, taskMetrics, _, err := statsSource.GetInstanceMetrics(testNotIncludeScStats, testNotIncludeGPUStats)
	requests, err := cs.metricsToPublishMetricRequests(ecstcs.TelemetryMessage{
		Metadata:    metadata,
		TaskMetrics: taskMetrics,
	})
	if err != nil {
		t.Fatal("Error creating publishMetricRequests: ", err)
	}
	taskArns := make(map[string]bool)
	for _, request := range requests {
		for _, taskMetric := range request.TaskMetrics {
			_, exists := taskArns[*taskMetric.TaskArn]
			if exists {
				t.Fatal("Duplicate task arn in requests: ", *taskMetric.TaskArn)
			}
			taskArns[*taskMetric.TaskArn] = true
		}
	}
	if len(requests) != expectedRequests {
		t.Errorf("Expected %d requests, got %d", expectedRequests, len(requests))
	}
	lastRequest := requests[expectedRequests-1]
	if !*lastRequest.Metadata.Fin {
		t.Error("Fin not set to true in last request")
	}
	requests = requests[:(expectedRequests - 1)]
	for i, request := range requests {
		if *request.Metadata.Fin {
			t.Errorf("Fin set to true in request %d/%d", i, (expectedRequests - 1))
		}
	}
}

// TestMetricsToPublishMetricRequestsNonIdleStatsSourcePaginationWithMetricsSize checks the correct pagination behavior
// due to metric size limit
func TestMetricsToPublishMetricRequestsNonIdleStatsSourcePaginationWithMetricsSize(t *testing.T) {
	tempLimit := publishMetricRequestSizeLimit
	publishMetricRequestSizeLimit = testPublishMetricRequestSizeLimitNonSC
	defer func() {
		publishMetricRequestSizeLimit = tempLimit
	}()

	expectedRequests := 2
	// Creates 3 task metrics, which translate to 2 batches,
	// {[Task1, Task2], [Task3]}
	numTasks := 3
	cs := tcsClientServer{}
	statsSource := nonIdleStatsSource{
		numTasks: numTasks,
	}
	metadata, taskMetrics, _, err := statsSource.GetInstanceMetrics(testNotIncludeScStats, testNotIncludeGPUStats)
	requests, err := cs.metricsToPublishMetricRequests(ecstcs.TelemetryMessage{
		Metadata:    metadata,
		TaskMetrics: taskMetrics,
	})
	if err != nil {
		t.Fatal("Error creating publishMetricRequests: ", err)
	}
	taskArns := make(map[string]bool)
	for _, request := range requests {
		for _, taskMetric := range request.TaskMetrics {
			_, exists := taskArns[*taskMetric.TaskArn]
			if exists {
				t.Fatal("Duplicate task arn in requests: ", *taskMetric.TaskArn)
			}
			taskArns[*taskMetric.TaskArn] = true
		}
	}
	if len(requests) != expectedRequests {
		t.Errorf("Expected %d requests, got %d", expectedRequests, len(requests))
	}
	lastRequest := requests[expectedRequests-1]
	if !*lastRequest.Metadata.Fin {
		t.Error("Fin not set to true in last request")
	}
	requests = requests[:(expectedRequests - 1)]
	for i, request := range requests {
		if *request.Metadata.Fin {
			t.Errorf("Fin set to true in request %d/%d", i, (expectedRequests - 1))
		}
	}
}

// TestMetricsToPublishMetricRequestsNonIdleInstanceMetricsStatsSource checks the Instance Metrics are included
// only in the first request of a batch.
func TestMetricsToPublishMetricRequestsNonIdleInstanceMetricsStatsSource(t *testing.T) {
	tempLimit := publishMetricRequestSizeLimit
	publishMetricRequestSizeLimit = testPublishMetricRequestSizeLimitNonSCWithInstanceMetrics
	defer func() {
		publishMetricRequestSizeLimit = tempLimit
	}()

	expectedRequests := 2
	// Creates 3 task metrics, which translate to 2 batches,
	// {[Task1, Task2], [Task3]}
	numTasks := 3
	cs := tcsClientServer{}
	statsSource := newNonIdleInstanceMetricsStatsSource(numTasks)
	metadata, taskMetrics, instanceMetrics, err := statsSource.GetInstanceMetrics(testNotIncludeScStats, testNotIncludeGPUStats)
	if err != nil {
		t.Errorf("Error getting Instance Metrics")
	}
	requests, err := cs.metricsToPublishMetricRequests(ecstcs.TelemetryMessage{
		InstanceMetrics: instanceMetrics,
		Metadata:        metadata,
		TaskMetrics:     taskMetrics,
	})
	taskArns := make(map[string]bool)
	for _, request := range requests {
		for _, taskMetric := range request.TaskMetrics {
			_, exists := taskArns[*taskMetric.TaskArn]
			if exists {
				t.Fatal("Duplicate task arn in requests: ", *taskMetric.TaskArn)
			}
			taskArns[*taskMetric.TaskArn] = true
		}
	}
	if len(requests) != expectedRequests {
		t.Errorf("Expected %d requests, got %d", expectedRequests, len(requests))
	}
	lastRequest := requests[expectedRequests-1]
	if !*lastRequest.Metadata.Fin {
		t.Error("Fin not set to true in last request")
	}
	requests = requests[:(expectedRequests - 1)]
	for i, request := range requests {
		if *request.Metadata.Fin {
			t.Errorf("Fin set to true in request %d/%d", i, (expectedRequests - 1))
		}
	}
	for i, req := range requests {
		if i == 0 {
			if req.InstanceMetrics == nil {
				t.Error("Instance Metrics not included in the first request")
				continue
			}
			if req.InstanceMetrics.GeneralMetricsPayload == nil {
				t.Error("GPU GeneralMetricsPayload not included in the first request's Instance Metrics")
			} else {
				assert.Equal(t, testInstanceGPUPayload(), req.InstanceMetrics.GeneralMetricsPayload,
					"first request should carry the instance GPU GeneralMetricsPayload unchanged")
			}
		}
		if i != 0 && req.InstanceMetrics != nil {
			t.Error("Instance Metrics included in the requests other than the first request")
		}
	}
}

func TestMetricsToPublishMetricRequestsServiceConnectStatsSource(t *testing.T) {
	tempLimit := publishMetricRequestSizeLimit
	publishMetricRequestSizeLimit = testPublishMetricRequestSizeLimitSC
	defer func() {
		publishMetricRequestSizeLimit = tempLimit
	}()

	testCases := []struct {
		name             string
		numTasks         int
		expectedRequests int
	}{
		{
			name:             "publish metrics requests with under 10 tasks with service connect stats",
			numTasks:         3,
			expectedRequests: 6,
		},
		{
			name:             "publish metrics requests with more than 10 tasks with service connect stats",
			numTasks:         20,
			expectedRequests: 40,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cs := tcsClientServer{}
			statsSource := newServiceConnectStatsSource(tc.numTasks)
			metadata, taskMetrics, _, _ := statsSource.GetInstanceMetrics(testIncludeScStats, testNotIncludeGPUStats)
			requests, err := cs.metricsToPublishMetricRequests(ecstcs.TelemetryMessage{
				Metadata:    metadata,
				TaskMetrics: taskMetrics,
			})
			if err != nil {
				t.Fatal("Error creating publishMetricRequests: ", err)
			}

			taskArns := make(map[string]bool)
			for _, request := range requests {
				for _, taskMetric := range request.TaskMetrics {
					_, exists := taskArns[*taskMetric.TaskArn]
					// if it is first part of task metric or a complete task metric being sent in this request
					// validate that ContainerMetrics is not empty
					if !exists {
						assert.NotEmpty(t, taskMetric.ContainerMetrics, "Expected Container metrics to be not empty")
					} else {
						// task metric with remaining service connect metrics being sent in the next request
						// validate that ContainerMetrics is empty
						assert.Empty(t, taskMetric.ContainerMetrics, "Expected Container metrics to be empty, got %d", len(taskMetric.ContainerMetrics))
					}
					taskArns[*taskMetric.TaskArn] = true
				}
			}
			assert.Equal(t, tc.expectedRequests, len(requests), "Wrong number of requests generated")
			lastRequest := requests[tc.expectedRequests-1]
			assert.True(t, *lastRequest.Metadata.Fin, "Fin not set to true in last request")
			requests = requests[:(tc.expectedRequests - 1)]
			for i, request := range requests {
				assert.False(t, *request.Metadata.Fin, "Fin set to true in request %d/%d", i, (tc.expectedRequests - 1))
			}
		})
	}
}

func testCS(conn *mock_wsconn.MockWebsocketConn, metricsMessages <-chan ecstcs.TelemetryMessage, healthMessages <-chan ecstcs.HealthMessage) wsclient.ClientServer {
	cfg := &wsclient.WSClientMinAgentConfig{
		AWSRegion:          "us-east-1",
		AcceptInsecureCert: true,
	}
	cs := New("https://aws.amazon.com/ecs", cfg, emptyDoctor, false, testPublishMetricsInterval,
		aws.NewCredentialsCache(testCreds), rwTimeout, metricsMessages, healthMessages, nil, metrics.NewNopEntryFactory()).(*tcsClientServer)
	cs.SetConnection(conn)
	return cs
}

// TestCloseClientServer tests the ws connection will be closed by tcs client when
// received the deregisterInstanceStream
func TestCloseClientServer(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)
	cs := testCS(conn, nil, nil)

	gomock.InOrder(
		conn.EXPECT().SetWriteDeadline(gomock.Any()).Return(nil),
		conn.EXPECT().WriteMessage(gomock.Any(), gomock.Any()),
		conn.EXPECT().SetWriteDeadline(gomock.Any()).Return(nil),
		conn.EXPECT().Close(),
	)

	err := cs.MakeRequest(&ecstcs.PublishMetricsRequest{})
	assert.Nil(t, err)

	err = cs.Disconnect()
	assert.Nil(t, err)
}

func TestAckPublishHealthHandlerCalled(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)
	cs := testCS(conn, nil, nil)

	ctx, _ := context.WithCancel(context.TODO())

	// Messages should be read from the connection at least once
	conn.EXPECT().SetReadDeadline(gomock.Any()).Return(nil).MinTimes(1)
	conn.EXPECT().ReadMessage().Return(1,
		[]byte(`{"type":"AckPublishHealth","message":{}}`), nil).MinTimes(1)
	// Invoked when closing the connection
	conn.EXPECT().SetWriteDeadline(gomock.Any()).Return(nil)
	conn.EXPECT().Close()

	handledPayload := make(chan *ecstcs.AckPublishHealth)

	reqHandler := func(payload *ecstcs.AckPublishHealth) {
		handledPayload <- payload
	}
	cs.AddRequestHandler(reqHandler)

	go cs.Serve(ctx)
	defer cs.Close()

	t.Log("Waiting for handler to return payload.")
	<-handledPayload
}

func TestHealthToPublishHealthRequests(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)

	cfg := &wsclient.WSClientMinAgentConfig{
		AWSRegion:          "us-east-1",
		AcceptInsecureCert: true,
		IsDocker:           true,
	}

	cs := New("", cfg, emptyDoctor, true, testPublishMetricsInterval, aws.NewCredentialsCache(testCreds), rwTimeout, nil, nil, nil, metrics.NewNopEntryFactory())
	cs.SetConnection(conn)

	testMetadata := &ecstcs.HealthMetadata{
		Cluster:           aws.String("TestCreatePublishHealthRequests"),
		ContainerInstance: aws.String("container_instance"),
		Fin:               aws.Bool(true),
		MessageId:         aws.String("message_id"),
	}

	testHealthMetrics := []*ecstcs.TaskHealth{
		{
			Containers: []*ecstcs.ContainerHealth{
				{
					ContainerName: aws.String("container1"),
					HealthStatus:  aws.String("HEALTHY"),
					StatusSince:   (*utils.Timestamp)(aws.Time(time.Now())),
				},
			},
			TaskArn:               aws.String("t1"),
			TaskDefinitionFamily:  aws.String("tdf1"),
			TaskDefinitionVersion: aws.String("1"),
		},
		{
			Containers: []*ecstcs.ContainerHealth{
				{
					ContainerName: aws.String("container2"),
					HealthStatus:  aws.String("HEALTHY"),
					StatusSince:   (*utils.Timestamp)(aws.Time(time.Now())),
				},
			},
			TaskArn:               aws.String("t2"),
			TaskDefinitionFamily:  aws.String("tdf2"),
			TaskDefinitionVersion: aws.String("2"),
		},
	}

	request, err := cs.(*tcsClientServer).healthToPublishHealthRequests(ecstcs.HealthMessage{
		Metadata:      testMetadata,
		HealthMetrics: testHealthMetrics,
	})

	assert.NoError(t, err)
	assert.Len(t, request, 1)
	assert.Len(t, request[0].Tasks, 2)

	assert.Equal(t, request[0].Metadata, testMetadata)
	assert.Equal(t, request[0].Tasks, testHealthMetrics)
}

func TestSessionClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)
	cs := testCS(conn, nil, nil)

	ctx, _ := context.WithCancel(context.TODO())

	// Messages should be read from the connection at least once
	conn.EXPECT().SetReadDeadline(gomock.Any()).Return(nil).MinTimes(1)
	conn.EXPECT().ReadMessage().Return(1,
		[]byte(`{"type":"AckPublishMetric","message":{}}`), nil).MinTimes(1)
	// Invoked when closing the connection
	conn.EXPECT().SetWriteDeadline(gomock.Any()).Return(nil)
	conn.EXPECT().Close()

	handledPayload := make(chan *ecstcs.AckPublishMetric)
	reqHandler := func(payload *ecstcs.AckPublishMetric) {
		handledPayload <- payload
	}
	cs.AddRequestHandler(reqHandler)

	go cs.Serve(ctx)
	// wait for the session start
	<-handledPayload
	cs.Close()
}

func TestGetInstanceStatuses(t *testing.T) {
	trueCheck := &trueHealthcheck{}
	falseCheck := &falseHealthcheck{}
	trueStatus := &ecstcs.InstanceStatus{
		LastStatusChange: (*utils.Timestamp)(aws.Time(trueCheck.GetStatusChangeTime())),
		LastUpdated:      (*utils.Timestamp)(aws.Time(trueCheck.GetLastHealthcheckTime())),
		Status:           aws.String(trueCheck.GetHealthcheckStatus().String()),
		Type:             aws.String(trueCheck.GetHealthcheckType()),
	}
	falseStatus := &ecstcs.InstanceStatus{
		LastStatusChange: (*utils.Timestamp)(aws.Time(falseCheck.GetStatusChangeTime())),
		LastUpdated:      (*utils.Timestamp)(aws.Time(falseCheck.GetLastHealthcheckTime())),
		Status:           aws.String(falseCheck.GetHealthcheckStatus().String()),
		Type:             aws.String(falseCheck.GetHealthcheckType()),
		StatusReason:     aws.String(falseCheck.GetStatusReason()),
	}

	testcases := []struct {
		name           string
		checks         []doctor.Healthcheck
		expectedResult []*ecstcs.InstanceStatus
	}{
		{
			name:           "empty checks",
			checks:         []doctor.Healthcheck{},
			expectedResult: nil,
		},
		{
			name:           "all true checks",
			checks:         []doctor.Healthcheck{trueCheck},
			expectedResult: []*ecstcs.InstanceStatus{trueStatus},
		},
		{
			name:           "all false checks",
			checks:         []doctor.Healthcheck{falseCheck},
			expectedResult: []*ecstcs.InstanceStatus{falseStatus},
		},
		{
			name:           "mixed checks of different types are all reported",
			checks:         []doctor.Healthcheck{trueCheck, falseCheck},
			expectedResult: []*ecstcs.InstanceStatus{trueStatus, falseStatus},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			newDoctor, _ := doctor.NewDoctor(tc.checks, testCluster, testContainerInstance)
			cs := tcsClientServer{
				doctor: newDoctor,
			}
			cs.doctor.RunHealthchecks()

			instanceStatuses := cs.getInstanceStatuses()
			assert.Equal(t, instanceStatuses, tc.expectedResult)
		})
	}
}

func TestGetPublishInstanceStatusRequest(t *testing.T) {
	trueCheck := &trueHealthcheck{}
	falseCheck := &falseHealthcheck{}
	trueStatus := &ecstcs.InstanceStatus{
		LastStatusChange: (*utils.Timestamp)(aws.Time(trueCheck.GetStatusChangeTime())),
		LastUpdated:      (*utils.Timestamp)(aws.Time(trueCheck.GetLastHealthcheckTime())),
		Status:           aws.String(trueCheck.GetHealthcheckStatus().String()),
		Type:             aws.String(trueCheck.GetHealthcheckType()),
	}
	falseStatus := &ecstcs.InstanceStatus{
		LastStatusChange: (*utils.Timestamp)(aws.Time(falseCheck.GetStatusChangeTime())),
		LastUpdated:      (*utils.Timestamp)(aws.Time(falseCheck.GetLastHealthcheckTime())),
		Status:           aws.String(falseCheck.GetHealthcheckStatus().String()),
		Type:             aws.String(falseCheck.GetHealthcheckType()),
		StatusReason:     aws.String(falseCheck.GetStatusReason()),
	}

	testcases := []struct {
		name             string
		checks           []doctor.Healthcheck
		expectedStatuses []*ecstcs.InstanceStatus
	}{
		{
			name:             "empty checks",
			checks:           []doctor.Healthcheck{},
			expectedStatuses: nil,
		},
		{
			name:             "all true checks",
			checks:           []doctor.Healthcheck{trueCheck},
			expectedStatuses: []*ecstcs.InstanceStatus{trueStatus},
		},
		{
			name:             "all false checks",
			checks:           []doctor.Healthcheck{falseCheck},
			expectedStatuses: []*ecstcs.InstanceStatus{falseStatus},
		},
		{
			name:             "mixed checks",
			checks:           []doctor.Healthcheck{trueCheck, falseCheck},
			expectedStatuses: []*ecstcs.InstanceStatus{trueStatus, falseStatus},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			newDoctor, _ := doctor.NewDoctor(tc.checks, testCluster, testContainerInstance)
			cs := tcsClientServer{
				doctor: newDoctor,
			}
			cs.doctor.RunHealthchecks()

			metadata := &ecstcs.InstanceStatusMetadata{
				Cluster:           aws.String(testCluster),
				ContainerInstance: aws.String(testContainerInstance),
				RequestId:         nil,
			}

			testMessage, err := cs.createInstanceStatusMessageFromDoctor()

			if tc.expectedStatuses != nil {
				expectedMessage := ecstcs.InstanceStatusMessage{
					Metadata: metadata,
					Statuses: tc.expectedStatuses,
				}
				testMessage.Metadata.RequestId = nil
				assert.Equal(t, testMessage, expectedMessage)
			} else {
				assert.Error(t, err, "Test failed")
			}
		})
	}
}

func TestAckPublishInstanceStatusHandlerCalled(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)
	cs := testCS(conn, nil, nil)

	ctx, _ := context.WithCancel(context.TODO())

	// Messages should be read from the connection at least once
	conn.EXPECT().SetReadDeadline(gomock.Any()).Return(nil).MinTimes(1)
	conn.EXPECT().ReadMessage().Return(1,
		[]byte(`{"type":"AckPublishInstanceStatus","message":{}}`), nil).MinTimes(1)
	// Invoked when closing the connection
	conn.EXPECT().SetWriteDeadline(gomock.Any()).Return(nil)
	conn.EXPECT().Close()

	handledPayload := make(chan *ecstcs.AckPublishInstanceStatus)

	reqHandler := func(payload *ecstcs.AckPublishInstanceStatus) {
		handledPayload <- payload
	}
	cs.AddRequestHandler(reqHandler)

	go cs.Serve(ctx)
	defer cs.Close()

	t.Log("Waiting for handler to return payload.")
	<-handledPayload
}

func TestEmptyChannelNonBlocking(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	ctx, cancel := context.WithCancel(context.TODO())

	telemetryMessages := make(chan ecstcs.TelemetryMessage, 10)
	healthMessages := make(chan ecstcs.HealthMessage, 10)

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)
	cs := testCS(conn, telemetryMessages, healthMessages).(*tcsClientServer)
	go cancelAfterWait(cancel)

	// verify publishMessages returns (empty channels) after context cancels
	cs.publishMessages(ctx)

	// verify message is polled out
	assert.Len(t, telemetryMessages, 0)
	assert.Len(t, healthMessages, 0)
}

func cancelAfterWait(cancel context.CancelFunc) {
	time.Sleep(5 * time.Second)
	cancel()
}

func TestInvalidFormatMessageOnChannel(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	ctx, _ := context.WithCancel(context.TODO())

	telemetryMessages := make(chan ecstcs.TelemetryMessage, 10)
	healthMessages := make(chan ecstcs.HealthMessage, 10)

	// channel will do type check when sending message. We can only test nil attribute case.
	telemetryMessages <- ecstcs.TelemetryMessage{}
	healthMessages <- ecstcs.HealthMessage{}

	conn := mock_wsconn.NewMockWebsocketConn(ctrl)
	cs := testCS(conn, telemetryMessages, healthMessages).(*tcsClientServer)
	go cs.publishMessages(ctx)
	time.Sleep(1 * time.Second) // wait for message polled

	// verify message is polled out
	assert.Len(t, telemetryMessages, 0)
	assert.Len(t, healthMessages, 0)

	// verify no request was made from the two ill-formed message
	conn.EXPECT().WriteMessage(gomock.Any(), gomock.Any()).Times(0)
}

// TestGetInstanceStatusesMergesChecksSharingAType covers how getInstanceStatuses
// merges health checks that report the same type (for example the GPU and the MPS
// daemon checks, which both report ACCELERATED_COMPUTE). The backend fails to apply
// a message that carries one type twice, so exactly one status per type must be
// produced: the worst status wins, ties keep the first registered check, and types
// keep their first-registered order.
func TestGetInstanceStatusesMergesChecksSharingAType(t *testing.T) {
	older := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := older.Add(time.Minute)
	ac := ecstcs.InstanceHealthCheckTypeAcceleratedCompute
	runtime := ecstcs.InstanceHealthCheckTypeContainerRuntime
	ebs := ecstcs.InstanceHealthCheckTypeEBSDaemon

	ok := ecstcs.InstanceHealthCheckStatusOk
	impaired := ecstcs.InstanceHealthCheckStatusImpaired
	insufficient := ecstcs.InstanceHealthCheckStatusInsufficientData
	initializing := ecstcs.InstanceHealthCheckStatusInitializing

	// expected describes one entry of the result, in order.
	type expected struct {
		healthcheckType string
		status          string
		reason          string
		updated         time.Time
		// statusChange is the expected lastStatusChange; it defaults to updated.
		statusChange time.Time
	}

	testcases := []struct {
		name     string
		checks   []*typedHealthcheck
		expected []expected
	}{
		{
			name:     "no checks produce no statuses",
			checks:   nil,
			expected: nil,
		},
		{
			name: "checks of different types are reported unchanged and in order",
			checks: []*typedHealthcheck{
				{healthcheckType: runtime, status: ok, updated: older},
				{healthcheckType: ebs, status: impaired, reason: "EBS daemon down", updated: newer},
			},
			expected: []expected{
				{runtime, "OK", "", older, time.Time{}},
				{ebs, "IMPAIRED", "EBS daemon down", newer, time.Time{}},
			},
		},
		{
			name: "IMPAIRED GPU wins over OK MPS and keeps its XID reason",
			checks: []*typedHealthcheck{
				{healthcheckType: ac, status: ok, updated: older},
				{healthcheckType: ac, status: impaired, reason: "XID_48", updated: newer},
			},
			expected: []expected{{ac, "IMPAIRED", "XID_48", newer, time.Time{}}},
		},
		{
			name: "IMPAIRED MPS wins over OK GPU regardless of registration order",
			checks: []*typedHealthcheck{
				{healthcheckType: ac, status: impaired, reason: "MPS daemon not serving", updated: older},
				{healthcheckType: ac, status: ok, updated: newer},
			},
			// lastStatusChange is the latest change among the checks, not the winner's.
			expected: []expected{{ac, "IMPAIRED", "MPS daemon not serving", older, newer}},
		},
		{
			name: "INSUFFICIENT_DATA outranks OK",
			checks: []*typedHealthcheck{
				{healthcheckType: ac, status: ok, updated: older},
				{healthcheckType: ac, status: insufficient, updated: newer},
			},
			expected: []expected{{ac, "INSUFFICIENT_DATA", "", newer, time.Time{}}},
		},
		{
			name: "IMPAIRED outranks INSUFFICIENT_DATA",
			checks: []*typedHealthcheck{
				{healthcheckType: ac, status: insufficient, updated: older},
				{healthcheckType: ac, status: impaired, reason: "XID_79", updated: newer},
			},
			expected: []expected{{ac, "IMPAIRED", "XID_79", newer, time.Time{}}},
		},
		{
			name: "OK outranks INITIALIZING",
			checks: []*typedHealthcheck{
				{healthcheckType: ac, status: initializing, updated: older},
				{healthcheckType: ac, status: ok, updated: newer},
			},
			expected: []expected{{ac, "OK", "", newer, time.Time{}}},
		},
		{
			name: "a tie keeps the first registered check",
			checks: []*typedHealthcheck{
				{healthcheckType: ac, status: impaired, reason: "first", updated: older},
				{healthcheckType: ac, status: impaired, reason: "second", updated: newer},
			},
			expected: []expected{{ac, "IMPAIRED", "first", older, newer}},
		},
		{
			name: "merging one type keeps the other types and their order",
			checks: []*typedHealthcheck{
				{healthcheckType: runtime, status: ok, updated: older},
				{healthcheckType: ac, status: ok, updated: older},
				{healthcheckType: ac, status: impaired, reason: "XID_48", updated: newer},
			},
			expected: []expected{
				{runtime, "OK", "", older, time.Time{}},
				{ac, "IMPAIRED", "XID_48", newer, time.Time{}},
			},
		},
		{
			name: "a worse check replaces in place, keeping the type's position",
			checks: []*typedHealthcheck{
				{healthcheckType: ac, status: ok, updated: older},
				{healthcheckType: runtime, status: ok, updated: older},
				{healthcheckType: ac, status: impaired, reason: "XID_48", updated: newer},
			},
			expected: []expected{
				{ac, "IMPAIRED", "XID_48", newer, time.Time{}},
				{runtime, "OK", "", older, time.Time{}},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			var checks []doctor.Healthcheck
			for _, c := range tc.checks {
				checks = append(checks, c)
			}
			newDoctor, err := doctor.NewDoctor(checks, testCluster, testContainerInstance)
			require.NoError(t, err)
			cs := tcsClientServer{doctor: newDoctor}

			statuses := cs.getInstanceStatuses()
			require.Len(t, statuses, len(tc.expected))
			for i, want := range tc.expected {
				got := statuses[i]
				assert.Equal(t, want.healthcheckType, aws.ToString(got.Type), "entry %d type", i)
				assert.Equal(t, want.status, aws.ToString(got.Status), "entry %d status", i)
				assert.Equal(t, want.reason, aws.ToString(got.StatusReason), "entry %d reason", i)
				assert.Equal(t, want.updated, time.Time(*got.LastUpdated), "entry %d lastUpdated", i)
				wantChange := want.statusChange
				if wantChange.IsZero() {
					wantChange = want.updated
				}
				assert.Equal(t, wantChange, time.Time(*got.LastStatusChange), "entry %d lastStatusChange", i)
			}
		})
	}
}

// TestGetInstanceStatusesKeepsMergedStatusChange walks the sequence of a GPU host with
// an XID and a stopped MPS daemon through getInstanceStatuses on the same client. For a
// type shared by two checks, lastStatusChange must be when the merged status changed,
// not the change time of whichever check currently wins.
func TestGetInstanceStatusesKeepsMergedStatusChange(t *testing.T) {
	ac := ecstcs.InstanceHealthCheckTypeAcceleratedCompute
	boot := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return boot.Add(time.Duration(minutes) * time.Minute) }

	// MPS is registered before GPU, so it wins ties, as in newDoctorWithHealthchecks.
	mps := &typedHealthcheck{healthcheckType: ac, status: ecstcs.InstanceHealthCheckStatusOk, updated: boot, statusChange: boot}
	gpu := &typedHealthcheck{healthcheckType: ac, status: ecstcs.InstanceHealthCheckStatusOk, updated: boot, statusChange: boot}
	newDoctor, err := doctor.NewDoctor([]doctor.Healthcheck{mps, gpu}, testCluster, testContainerInstance)
	require.NoError(t, err)
	cs := tcsClientServer{doctor: newDoctor}

	set := func(check *typedHealthcheck, status ecstcs.InstanceHealthCheckStatus, minutes int) {
		check.status = status
		check.updated = at(minutes)
		check.statusChange = at(minutes)
	}

	steps := []struct {
		name       string
		apply      func()
		wantStatus string
		wantChange time.Time
	}{
		{"both OK since boot", func() {}, "OK", boot},
		{"GPU reports an XID", func() { set(gpu, ecstcs.InstanceHealthCheckStatusImpaired, 5) }, "IMPAIRED", at(5)},
		{"MPS also impaired, merged status unchanged", func() { set(mps, ecstcs.InstanceHealthCheckStatusImpaired, 7) }, "IMPAIRED", at(5)},
		{"MPS recovers, merged status unchanged", func() { set(mps, ecstcs.InstanceHealthCheckStatusOk, 9) }, "IMPAIRED", at(5)},
		// A TCS reconnect creates a new client; the doctor, and what it remembers, stays.
		{"TCS reconnects, merged status unchanged", func() { cs = tcsClientServer{doctor: newDoctor} }, "IMPAIRED", at(5)},
		{"GPU recovers, merged status changes", func() { set(gpu, ecstcs.InstanceHealthCheckStatusOk, 11) }, "OK", at(11)},
	}
	for _, step := range steps {
		step.apply()
		statuses := cs.getInstanceStatuses()
		require.Len(t, statuses, 1, step.name)
		assert.Equal(t, step.wantStatus, aws.ToString(statuses[0].Status), step.name)
		assert.Equal(t, step.wantChange, time.Time(*statuses[0].LastStatusChange), step.name)
	}
}
