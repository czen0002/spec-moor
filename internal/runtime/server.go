package runtime

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

const shutdownTimeout = 10 * time.Second

type Server struct {
	http.Server
	BeforeDrain func()
}

func NewServer(holder *Holder, history *History) *Server {
	return &Server{Server: http.Server{
		Handler:                      handler{holder: holder, history: history},
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            5 * time.Second,
		ReadTimeout:                  30 * time.Second,
		WriteTimeout:                 30 * time.Second,
		IdleTimeout:                  60 * time.Second,
	}}
}

// Run serves the bound listener until cancellation or a serve failure and drains
// existing handlers before it returns, subject to the shutdown deadline.
func (s *Server) Run(ctx context.Context, listener net.Listener, ready func()) error {
	base := context.Background()
	if s.BaseContext != nil {
		base = s.BaseContext(listener)
	}
	requestCtx, cancelRequests := context.WithCancel(base)
	s.BaseContext = func(net.Listener) context.Context { return requestCtx }

	done := make(chan error, 1)
	go func() { done <- s.Serve(listener) }()
	if ready != nil {
		ready()
	}

	var serveErr error
	select {
	case serveErr = <-done:
	case <-ctx.Done():
	}
	if s.BeforeDrain != nil {
		s.BeforeDrain()
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err := s.Shutdown(drainCtx)
	// A pipelined byte can stop net/http from noticing a subsequent socket close.
	cancelRequests()
	if err != nil {
		err = errors.Join(err, s.Close())
	}
	if serveErr == nil {
		serveErr = <-done
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, err)
}
