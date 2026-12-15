package metrics_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/arcorbis/action-runner-scaler/internal/metrics"
)

// serve listens on a free loopback port and serves the registry until the end of the test.
// It returns the base URL and a function that stops the server and returns the error of Serve.
func serve(t *testing.T, registry *metrics.Registry) (string, func() error) {
	t.Helper()
	listener, err := metrics.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- registry.Serve(ctx, listener) }()
	var result error
	stopped := false
	stop := func() error {
		if !stopped {
			cancel()
			stopped = true
			select {
			case result = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("Serve did not return after the cancel")
			}
		}
		return result
	}
	t.Cleanup(func() { _ = stop() })
	return "http://" + listener.Addr().String(), stop
}

func get(t *testing.T, method, url string) (int, string) {
	t.Helper()
	request, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(body)
}

func TestTheEndpointServesTheRegistryOnLoopback(t *testing.T) {
	registry, _ := newRegistry(t)
	registry.SetMaxRunners("small", 4)
	url, _ := serve(t, registry)
	if err := testutil.ScrapeAndCompare(url+"/metrics", strings.NewReader(`
# HELP runner_scaler_max_runners Largest number of runners of the class at once.
# TYPE runner_scaler_max_runners gauge
runner_scaler_max_runners{runner_class="small"} 4
# HELP runner_scaler_build_info Always 1, with the version of the scaler as a label.
# TYPE runner_scaler_build_info gauge
runner_scaler_build_info{version="v1.2.3"} 1
`), "runner_scaler_max_runners", "runner_scaler_build_info"); err != nil {
		t.Error(err)
	}
	_, body := get(t, http.MethodGet, url+"/metrics")
	wanted := []string{"go_goroutines", "go_memstats_alloc_bytes"}
	if runtime.GOOS == "linux" {
		wanted = append(wanted, "process_start_time_seconds")
	}
	for _, name := range wanted {
		if !strings.Contains(body, "\n"+name+" ") {
			t.Errorf("the scrape has no %s", name)
		}
	}
}

func TestTheEndpointAnswersOnlyAGetOfMetrics(t *testing.T) {
	registry, _ := newRegistry(t)
	url, _ := serve(t, registry)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/metrics", http.StatusOK},
		{http.MethodPost, "/metrics", http.StatusMethodNotAllowed},
		{http.MethodGet, "/", http.StatusNotFound},
		{http.MethodGet, "/debug/pprof/", http.StatusNotFound},
	} {
		if status, _ := get(t, c.method, url+c.path); status != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, status, c.want)
		}
	}
}

func TestServeStopsWhenItsContextEnds(t *testing.T) {
	registry, _ := newRegistry(t)
	url, stop := serve(t, registry)
	if status, _ := get(t, http.MethodGet, url+"/metrics"); status != http.StatusOK {
		t.Fatalf("GET = %d before the stop", status)
	}
	if err := stop(); err != nil {
		t.Fatalf("Serve = %v, want nil after the cancel", err)
	}
	if _, err := http.Get(url + "/metrics"); err == nil {
		t.Fatal("the endpoint still answers after the cancel")
	}
}

func TestAClientThatSendsNoHeaderIsCutOff(t *testing.T) {
	t.Parallel()
	registry, _ := newRegistry(t)
	url, _ := serve(t, registry)
	connection, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := connection.Write([]byte("GET /metrics HTTP/1.1\r\n")); err != nil {
		t.Fatal(err)
	}
	if err := connection.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = io.ReadAll(connection)
	if err != nil {
		t.Fatalf("the server kept a connection without a header open: %v", err)
	}
	if waited := time.Since(start); waited > 15*time.Second {
		t.Errorf("the server waited %s for a header, want a short timeout", waited)
	}
}

func TestAListenFailureNamesNeitherTheAddressNorThePort(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	address := taken.Addr().String()
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		address string
		hidden  []string
	}{
		"port in use":  {address, []string{"127.0.0.1", port}},
		"invalid port": {"127.0.0.1:99999", []string{"127.0.0.1", "99999"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			listener, err := metrics.Listen(c.address)
			if err == nil {
				listener.Close()
				t.Fatal("Listen succeeded")
			}
			for _, hidden := range c.hidden {
				if strings.Contains(err.Error(), hidden) {
					t.Errorf("the error %q holds %q", err, hidden)
				}
			}
			if !strings.Contains(err.Error(), "metrics") {
				t.Errorf("the error %q does not say what failed", err)
			}
		})
	}
	listener, err := metrics.Listen(address)
	if err == nil {
		listener.Close()
		t.Fatal("Listen succeeded on a port in use")
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("the error %v does not keep its cause", err)
	}
}
