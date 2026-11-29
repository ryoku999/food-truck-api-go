package main

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	engineTypes "github.com/zishang520/engine.io/v2/types"
	"github.com/zishang520/socket.io/v2/socket"
)

var agentTokenPattern = regexp.MustCompile("(?i)^[a-f0-9]{64}$")

type realtime struct {
	server       *socket.Server
	ops, workers socket.Namespace
	handler      http.Handler
}

func (r *realtime) close() { r.server.Close(nil) }

func (a *application) newRealtime() (*realtime, error) {
	server := socket.NewServer(nil, nil)
	options := socket.DefaultServerOptions()
	var origins []any
	for _, origin := range strings.Split(env("CORS_ORIGINS", "http://localhost:5173,http://localhost:7000"), ",") {
		origins = append(origins, strings.TrimSpace(origin))
	}
	options.SetCors(&engineTypes.Cors{Origin: origins, Methods: []string{"GET", "POST"}, Credentials: true, OptionsSuccessStatus: 204})
	r := &realtime{server: server, ops: server.Of("/operations", nil), workers: server.Of("/printer-worker", nil), handler: server.ServeHandler(options)}
	if err := r.ops.On("connection", func(args ...any) {
		s := args[0].(*socket.Socket)
		req := &http.Request{Header: http.Header(s.Handshake().Headers)}
		cookie, err := req.Cookie(env("AUTH_ACCESS_COOKIE_NAME", "food-truck-access"))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err == nil {
			u, err := a.accessUser(ctx, cookie.Value)
			if err == nil {
				s.Join(socket.Room("user:"+u.ID), socket.Room("role:"+u.Role))
				_ = s.Emit("operations.ready", eventEnvelope(object{"userRole": u.Role}))
				return
			}
		}
		_ = s.Emit("operations.error", eventEnvelope(object{"message": "No autorizado"}))
		s.Disconnect(true)
	}); err != nil {
		return nil, err
	}
	if err := r.workers.On("connection", func(args ...any) {
		s := args[0].(*socket.Socket)
		auth, _ := s.Handshake().Auth.(map[string]any)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		id, err := a.authenticateAgent(ctx, a.pool, str(auth["token"]))
		cancel()
		if err != nil {
			s.Disconnect(true)
			return
		}
		s.Join(socket.Room("agent:"+id), socket.Room("workers"))
		heartbeat, stop := context.WithCancel(context.Background())
		if err := s.Once("disconnect", func(...any) { stop() }); err != nil {
			stop()
		}
		go func() {
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-heartbeat.Done():
					return
				case <-ticker.C:
					check, cancel := context.WithTimeout(heartbeat, 3*time.Second)
					_, err := a.authenticateAgent(check, a.pool, str(auth["token"]))
					cancel()
					var rejected *apiError
					if errors.As(err, &rejected) && rejected.status == http.StatusUnauthorized {
						s.Disconnect(true)
						return
					}
				}
			}
		}()
		_ = s.Emit("printer-worker.ready", eventEnvelope(object{"agentId": id}))
	}); err != nil {
		return nil, err
	}
	return r, nil
}

func eventEnvelope(data any) object { return object{"occurredAt": timestamp(), "data": data} }

func (a *application) emit(event string, data any, roles string, users ...string) {
	if a.events == nil {
		return
	}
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
		_ = a.events.ops.To(rooms...).Emit(event, eventEnvelope(data))
	}
}

func (a *application) wakeWorkers() {
	if a.events != nil {
		_ = a.events.workers.To(socket.Room("workers")).Emit("printer.jobs.available", object{"occurredAt": timestamp()})
	}
}

func (a *application) authenticateAgent(ctx context.Context, q querier, token string) (string, error) {
	if !agentTokenPattern.MatchString(token) {
		return "", unauthorized("Unauthorized")
	}
	var id string
	err := q.QueryRow(ctx, `UPDATE printer_agents SET "lastSeenAt"=CURRENT_TIMESTAMP,"updatedAt"=CURRENT_TIMESTAMP WHERE "tokenHash"=$1 AND active RETURNING id::text`, hashToken(token)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", unauthorized("Unauthorized")
	}
	return id, err
}
