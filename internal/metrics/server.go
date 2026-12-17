package metrics

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"syscall"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// EndpointError is a failure of the endpoint to listen or to serve. Its message holds neither the address nor the port.
type EndpointError struct {
	// action is what failed: listen or serve.
	action string
	cause  error
}

func (e *EndpointError) Error() string {
	var errno syscall.Errno
	if errors.As(e.cause, &errno) {
		return "metrics endpoint: " + e.action + ": " + errno.Error()
	}
	return "metrics endpoint: " + e.action + " failed"
}

func (e *EndpointError) Unwrap() error {
	return e.cause
}

// Listen listens on the TCP address of the endpoint. A failure is an *EndpointError.
func Listen(address string) (net.Listener, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, &EndpointError{action: "listen", cause: err}
	}
	return listener, nil
}

// Serve answers GET /metrics on listener with the registry until ctx ends, then shuts the server down and returns nil.
// Any other path is not found, and any other method on /metrics is not allowed.
func (r *Registry) Serve(ctx context.Context, listener net.Listener) error {
	mux := http.NewServeMux()
	mux.Handle("GET "+metricsPath, promhttp.HandlerFor(r.registry, promhttp.HandlerOpts{}))
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		// The log is JSON lines: the plain text of the server goes nowhere.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
	}()
	err := server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		<-stopped
		return nil
	}
	return &EndpointError{action: "serve", cause: err}
}
