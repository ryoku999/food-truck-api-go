package realtime

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/shared"

	engineTypes "github.com/zishang520/engine.io/v2/types"
	"github.com/zishang520/socket.io/v2/socket"
)

type Publisher interface {
	Emit(event string, data any, roles string, users ...string)
	WakeWorkers()
}

type OperationsAuth func(context.Context, string) (id, role string, err error)
type WorkerAuth func(context.Context, string) (id string, err error)

type Server struct {
	server       *socket.Server
	ops, workers socket.Namespace
	handler      http.Handler
	stop         context.CancelFunc
	closeOnce    sync.Once
}

func Open(parent context.Context, origins []string, cookieName string, opsAuth OperationsAuth, workerAuth WorkerAuth) (*Server, error) {
	ctx, stop := context.WithCancel(parent)
	server := socket.NewServer(nil, nil)
	options := socket.DefaultServerOptions()
	allowed := make([]any, len(origins))
	for i, origin := range origins {
		allowed[i] = origin
	}
	options.SetCors(&engineTypes.Cors{Origin: allowed, Methods: []string{"GET", "POST"}, Credentials: true, OptionsSuccessStatus: http.StatusNoContent})
	r := &Server{server: server, ops: server.Of("/operations", nil), workers: server.Of("/printer-worker", nil), handler: server.ServeHandler(options), stop: stop}
	// Native agents do not send Origin. Browsers must match the REST allowlist.
	next := r.handler
	r.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if ctx.Err() != nil {
			http.Error(w, "Server shutting down", http.StatusServiceUnavailable)
			return
		}
		if origin := req.Header.Get("Origin"); origin != "" && !slices.Contains(origins, origin) && !slices.Contains(origins, "*") {
			http.Error(w, "Forbidden origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, req)
	})
	if err := r.ops.On("connection", func(args ...any) {
		s := args[0].(*socket.Socket)
		req := &http.Request{Header: http.Header(s.Handshake().Headers)}
		cookie, err := req.Cookie(cookieName)
		if err == nil {
			check, cancel := context.WithTimeout(ctx, 5*time.Second)
			id, role, err := opsAuth(check, cookie.Value)
			cancel()
			if err == nil {
				s.Join(socket.Room("user:"+id), socket.Room("role:"+role))
				_ = s.Emit("operations.ready", envelope(shared.Object{"userRole": role}))
				return
			}
		}
		_ = s.Emit("operations.error", envelope(shared.Object{"message": "No autorizado"}))
		s.Disconnect(false)
	}); err != nil {
		r.Close()
		return nil, err
	}
	if err := r.workers.On("connection", func(args ...any) {
		s := args[0].(*socket.Socket)
		auth, _ := s.Handshake().Auth.(map[string]any)
		token := shared.String(auth["token"])
		heartbeat, cancel := context.WithCancel(ctx)
		if err := s.Once("disconnect", func(...any) { cancel() }); err != nil {
			cancel()
			s.Disconnect(true)
			return
		}
		if !s.Connected() {
			cancel()
			return
		}
		check, finish := context.WithTimeout(heartbeat, 5*time.Second)
		id, err := workerAuth(check, token)
		finish()
		if err != nil || heartbeat.Err() != nil {
			cancel()
			s.Disconnect(true)
			return
		}
		s.Join(socket.Room("agent:"+id), socket.Room("workers"))
		_ = s.Emit("printer-worker.ready", envelope(shared.Object{"agentId": id}))
		go checkWorker(heartbeat, cancel, s, token, workerAuth)
	}); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

func checkWorker(ctx context.Context, cancel context.CancelFunc, s *socket.Socket, token string, auth WorkerAuth) {
	defer cancel()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			check, finish := context.WithTimeout(ctx, 3*time.Second)
			_, err := auth(check, token)
			finish()
			var rejected *apperror.Error
			if errors.As(err, &rejected) && rejected.Status == http.StatusUnauthorized {
				s.Disconnect(true)
				return
			}
		}
	}
}

func (r *Server) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.handler.ServeHTTP(w, req)
}

func (r *Server) Close() {
	r.closeOnce.Do(func() {
		r.stop()
		r.server.Close(nil)
	})
}

func envelope(data any) shared.Object {
	return shared.Object{"occurredAt": shared.Timestamp(), "data": data}
}

func (r *Server) Emit(event string, data any, roles string, users ...string) {
	var rooms []socket.Room
	for _, role := range strings.Fields(roles) {
		rooms = append(rooms, socket.Room("role:"+role))
	}
	for _, id := range users {
		if id != "" {
			rooms = append(rooms, socket.Room("user:"+id))
		}
	}
	if len(rooms) > 0 {
		_ = r.ops.To(rooms...).Emit(event, envelope(data))
	}
}

func (r *Server) WakeWorkers() {
	_ = r.workers.To(socket.Room("workers")).Emit("printer.jobs.available", shared.Object{"occurredAt": shared.Timestamp()})
}
