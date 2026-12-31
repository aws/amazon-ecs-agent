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

package appnet

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/amazon-ecs-agent/ecs-agent/utils/retry"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/gorilla/mux"
	prometheus "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
)

const (
	testUDSPath  = "/tmp/appnet_admin.sock"
	testStatsUrl = "http://thingie/stats/are/cool?true&key=value"
	testDrainUrl = "http://widget/drain/connections?all_of_them&key=value"
)

var (
	typeCounter      = prometheus.MetricType_COUNTER
	typeHistogram    = prometheus.MetricType_HISTOGRAM
	mockedValidStats = map[string]*prometheus.MetricFamily{
		"MetricFamily1": {
			Name: aws.String("MetricFamily1"),
			Type: &typeCounter,
			Metric: []*prometheus.Metric{
				{
					Label: []*prometheus.LabelPair{
						{
							Name:  aws.String("dimensionA"),
							Value: aws.String("value1"),
						},
						{
							Name:  aws.String("dimensionB"),
							Value: aws.String("value2"),
						},
					},
					Counter: &prometheus.Counter{
						Value: aws.Float64(1),
					},
				},
			},
		},
		"MetricFamily2": {
			Name: aws.String("MetricFamily2"),
			Type: &typeHistogram,
			Metric: []*prometheus.Metric{
				{
					Label: []*prometheus.LabelPair{
						{
							Name:  aws.String("dimensionX"),
							Value: aws.String("value1"),
						},
						{
							Name:  aws.String("dimensionY"),
							Value: aws.String("value2"),
						},
					},
					Histogram: &prometheus.Histogram{
						Bucket: []*prometheus.Bucket{
							{
								CumulativeCount: aws.Uint64(1),
								UpperBound:      aws.Float64(0.5),
							},
						},
					},
				},
			},
		},
	}
)

// setupTestUdsServer starts a UDS HTTP server. Its stats endpoint responds with the given statuses in
// order, repeating the last one, and a 200 response carries rawResponse as its body. statsRequestCount
// is set to the number of stats requests received.
func setupTestUdsServer(t *testing.T, statsStatuses []int, rawResponse string, statsRequestCount *atomic.Int32) *httptest.Server {
	t.Helper()
	r := mux.NewRouter()
	r.HandleFunc("/stats/are/cool", func(w http.ResponseWriter, r *http.Request) {
		attempt := int(statsRequestCount.Add(1)) - 1
		assert.Equal(t, http.MethodGet, r.Method)
		assert.True(t, r.URL.Query().Has("true"))
		assert.Equal(t, "value", r.URL.Query().Get("key"))
		if attempt >= len(statsStatuses) {
			attempt = len(statsStatuses) - 1
		}
		if statsStatuses[attempt] != http.StatusOK {
			w.WriteHeader(statsStatuses[attempt])
			return
		}
		fmt.Fprintf(w, "%s", rawResponse)
	})
	r.HandleFunc("/drain/connections", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.True(t, r.URL.Query().Has("all_of_them"))
		assert.Equal(t, "value", r.URL.Query().Get("key"))
		fmt.Fprintf(w, "%s", rawResponse)
	})
	ts := httptest.NewUnstartedServer(r)
	l, err := net.Listen("unix", testUDSPath)
	if err != nil {
		t.Fatal("Error setting up test UDS HTTP server", err)
	}
	ts.Listener.Close()
	ts.Listener = l
	ts.Start()
	return ts
}

// useFastRetryBackoff replaces the one-second retry backoff with a one-millisecond one for the test.
// It changes a package-level variable, and the tests in this file share testUDSPath, so these tests
// must not run in parallel.
func useFastRetryBackoff(t *testing.T) {
	t.Helper()
	originalBackoff := oneSecondBackoffNoJitter
	oneSecondBackoffNoJitter = retry.NewExponentialBackoff(time.Millisecond, time.Millisecond, 0, 1)
	t.Cleanup(func() {
		oneSecondBackoffNoJitter = originalBackoff
	})
}

func TestGetStats(t *testing.T) {
	useFastRetryBackoff(t)

	validRawStats := `# TYPE MetricFamily1 counter
			MetricFamily1{dimensionA="value1", dimensionB="value2"} 1
			# TYPE MetricFamily2 histogram
			MetricFamily2{dimensionX="value1", dimensionY="value2", le="0.5"} 1
			`

	for _, tc := range []struct {
		name                  string
		udsPath               string
		statsStatuses         []int
		rawStats              string
		expectedResult        map[string]*prometheus.MetricFamily
		expectedRequestCount  int
		isErrorExpected       bool
		expectedErrorContains string
	}{
		{
			name:                 "happy case with valid counter and histogram metrics",
			udsPath:              testUDSPath,
			statsStatuses:        []int{http.StatusOK},
			rawStats:             validRawStats,
			expectedResult:       mockedValidStats,
			expectedRequestCount: 1,
			isErrorExpected:      false,
		},
		{
			name:          "sad case with invalid metrics is not retried",
			udsPath:       testUDSPath,
			statsStatuses: []int{http.StatusOK},
			rawStats: `# TYPE MetricFamily1 counter
				bad metric 1
				# TYPE MetricFamily2 histogram
				bad metric 2
				`,
			expectedResult:        nil,
			expectedRequestCount:  1,
			isErrorExpected:       true,
			expectedErrorContains: "text format parsing error",
		},
		{
			name:                  "sad case with a throttled response is retried",
			udsPath:               testUDSPath,
			statsStatuses:         []int{http.StatusTooManyRequests},
			rawStats:              validRawStats,
			expectedResult:        nil,
			expectedRequestCount:  3,
			isErrorExpected:       true,
			expectedErrorContains: "received non-OK HTTP status 429 from Service Connect stats endpoint",
		},
		{
			name:                  "sad case with a server error response is retried",
			udsPath:               testUDSPath,
			statsStatuses:         []int{http.StatusInternalServerError},
			rawStats:              validRawStats,
			expectedResult:        nil,
			expectedRequestCount:  3,
			isErrorExpected:       true,
			expectedErrorContains: "received non-OK HTTP status 500 from Service Connect stats endpoint",
		},
		{
			name:                  "sad case with a not found response is not retried",
			udsPath:               testUDSPath,
			statsStatuses:         []int{http.StatusNotFound},
			rawStats:              validRawStats,
			expectedResult:        nil,
			expectedRequestCount:  1,
			isErrorExpected:       true,
			expectedErrorContains: "received non-OK HTTP status 404 from Service Connect stats endpoint",
		},
		{
			name:                 "throttled response followed by a successful retry",
			udsPath:              testUDSPath,
			statsStatuses:        []int{http.StatusTooManyRequests, http.StatusOK},
			rawStats:             validRawStats,
			expectedResult:       mockedValidStats,
			expectedRequestCount: 2,
			isErrorExpected:      false,
		},
		{
			name:                  "invalid UDS path",
			udsPath:               "/this/doesnt/exist.sock",
			statsStatuses:         []int{http.StatusOK},
			rawStats:              validRawStats,
			expectedResult:        nil,
			expectedRequestCount:  0,
			isErrorExpected:       true,
			expectedErrorContains: "dial unix /this/doesnt/exist.sock: connect: no such file or directory",
		},
		{
			name:                  "blank UDS path",
			udsPath:               "",
			statsStatuses:         []int{http.StatusOK},
			rawStats:              validRawStats,
			expectedResult:        nil,
			expectedRequestCount:  0,
			isErrorExpected:       true,
			expectedErrorContains: "appnet client: Path to appnet admin socket was blank",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requestCount atomic.Int32
			ts := setupTestUdsServer(t, tc.statsStatuses, tc.rawStats, &requestCount)
			t.Cleanup(func() {
				ts.Close()
			})
			stats, err := CreateClient().GetStats(tc.udsPath, testStatsUrl)
			assert.Equal(t, tc.expectedResult, stats)
			if tc.isErrorExpected {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), tc.expectedErrorContains)
				}
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tc.expectedRequestCount, int(requestCount.Load()))
		})
	}
}

func TestDrainInboundConnections(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		udsPath               string
		isErrorExpected       bool
		expectedErrorContains string
	}{
		{
			name:            "happy case with valid uds path",
			udsPath:         testUDSPath,
			isErrorExpected: false,
		},
		{
			name:                  "sad case with invalid uds path",
			udsPath:               "/this/doesnt/exist.sock",
			isErrorExpected:       true,
			expectedErrorContains: "dial unix /this/doesnt/exist.sock: connect: no such file or directory",
		},
		{
			name:                  "sad case with blank uds path",
			udsPath:               "",
			isErrorExpected:       true,
			expectedErrorContains: "appnet client: Path to appnet admin socket was blank",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := setupTestUdsServer(t, []int{http.StatusOK}, "not important", &atomic.Int32{})
			t.Cleanup(func() {
				ts.Close()
			})
			err := CreateClient().DrainInboundConnections(tc.udsPath, testDrainUrl)
			if tc.isErrorExpected {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tc.expectedErrorContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestGetStatsRetriesConnectionErrors checks that a stats request that fails with a connection error
// is attempted 3 times.
func TestGetStatsRetriesConnectionErrors(t *testing.T) {
	useFastRetryBackoff(t)

	// A server that closes every connection before it sends a response.
	l, err := net.Listen("unix", testUDSPath)
	if err != nil {
		t.Fatal("Error setting up test UDS listener", err)
	}
	t.Cleanup(func() {
		l.Close()
	})
	var connectionCount atomic.Int32
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			connectionCount.Add(1)
			conn.Close()
		}
	}()

	_, err = CreateClient().GetStats(testUDSPath, testStatsUrl)
	assert.Error(t, err)
	assert.Equal(t, 3, int(connectionCount.Load()))
}
