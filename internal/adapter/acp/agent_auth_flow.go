package acp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

type authFlow struct {
	mu        sync.Mutex
	state     AuthFlowState
	user      int64
	agent     string
	binding   string
	cancel    context.CancelFunc
	response  chan AuthResponse
	submitted bool
}

func (f *authFlow) snapshot() AuthFlowState {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.state
	if s.Interaction != nil {
		copy := *s.Interaction
		s.Interaction = &copy
	}
	return s
}

func (f *authFlow) waitFor(interaction AuthInteraction) {
	f.mu.Lock()
	defer f.mu.Unlock()
	interaction.ID = uuid.NewString()
	f.state.Phase = "waiting"
	f.state.Interaction = &interaction
	f.submitted = false
}

func (f *authFlow) phase(phase, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.Phase = phase
	f.state.Message = message
	f.state.Interaction = nil
}

func (f *authFlow) respond(v AuthResponse) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.state.Interaction
	if f.state.Phase != "waiting" || i == nil || i.ID != v.InteractionID {
		return ErrAuthInput
	}
	switch i.Type {
	case "credentials":
		if f.submitted || len(v.Values) != len(i.Fields) {
			return ErrAuthInput
		}
		for _, field := range i.Fields {
			value := strings.TrimSpace(v.Values[field.Name])
			if len(value) == 0 || len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
				return ErrAuthInput
			}
			v.Values[field.Name] = value
		}
	case "terminal":
		if v.Key != "" {
			if v.Data != "" || terminalKeys[v.Key] == "" {
				return ErrAuthInput
			}
		} else if len(v.Data) == 0 || len(v.Data) > 4096 || strings.ContainsAny(strings.TrimRight(v.Data, "\r\n"), "\x00\r\n\x1b") {
			return ErrAuthInput
		}
	case "browser":
		if f.submitted || (v.Action != "accept" && v.Action != "decline") {
			return ErrAuthInput
		}
	default:
		return ErrAuthInput
	}
	select {
	case f.response <- v:
		f.submitted = true
		return nil
	default:
		return ErrAuthBusy
	}
}

func (f *authFlow) input(ctx context.Context) (AuthResponse, error) {
	select {
	case v := <-f.response:
		return v, nil
	case <-ctx.Done():
		return AuthResponse{}, ctx.Err()
	}
}

func (s *AgentAuth) latest(user int64, agent string) *authFlow {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *authFlow
	for _, flow := range s.flows {
		if flow.user == user && flow.agent == agent && (latest == nil || flow.state.ExpiresAt.After(latest.state.ExpiresAt)) {
			latest = flow
		}
	}
	return latest
}

func (s *AgentAuth) Flow(tc *tenant.Context, ag *store.AgentRecord, id string) (*authFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.flows[id]
	if f == nil || f.user != tc.UserID || f.agent != ag.ID || f.binding != s.binding(tc, ag) {
		return nil, ErrAuthFlow
	}
	return f, nil
}

func (s *AgentAuth) ReadFlow(tc *tenant.Context, ag *store.AgentRecord, id string) (AuthFlowState, error) {
	f, err := s.Flow(tc, ag, id)
	if err != nil {
		return AuthFlowState{}, err
	}
	return f.snapshot(), nil
}

func (s *AgentAuth) Respond(tc *tenant.Context, ag *store.AgentRecord, id string, v AuthResponse) error {
	f, err := s.Flow(tc, ag, id)
	if err != nil {
		return err
	}
	return f.respond(v)
}

func (s *AgentAuth) Cancel(tc *tenant.Context, ag *store.AgentRecord, id string) error {
	f, err := s.Flow(tc, ag, id)
	if err != nil {
		return err
	}
	f.cancel()
	return nil
}

func (s *AgentAuth) run(tc *tenant.Context, ag *store.AgentRecord, work func(context.Context, *authFlow) error) (AuthFlowState, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return AuthFlowState{}, ErrAuthUnsupported
	}
	for id, f := range s.flows {
		if time.Now().After(f.state.ExpiresAt.Add(5 * time.Minute)) {
			delete(s.flows, id)
		}
	}
	if len(s.flows) >= 128 {
		s.mu.Unlock()
		return AuthFlowState{}, ErrAuthBusy
	}
	binding := s.binding(tc, ag)
	finish, err := s.adapter.beginAuthChange(binding, ag.ID)
	if err != nil {
		s.mu.Unlock()
		return AuthFlowState{}, err
	}
	expires := time.Now().Add(12 * time.Minute)
	ctx, cancel := context.WithDeadline(context.Background(), expires)
	f := &authFlow{state: AuthFlowState{ID: uuid.NewString(), Phase: "starting", ExpiresAt: expires}, user: tc.UserID, agent: ag.ID, binding: binding, cancel: cancel, response: make(chan AuthResponse, 1)}
	s.flows[f.state.ID] = f
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer cancel()
		var err error
		if d := LookupProvider(ag); tc.IsAdmin() && d != nil {
			var unlock func()
			unlock, err = account.Lock(ctx, d.ID, ag.Env)
			if err == nil {
				err = work(ctx, f)
				unlock()
			}
		} else {
			err = work(ctx, f)
		}
		finish()
		if s.onChange != nil {
			s.onChange(ag.ID)
		}
		switch {
		case err == nil:
			f.phase("succeeded", "")
		case errors.Is(ctx.Err(), context.Canceled):
			f.phase("cancelled", "登录已取消")
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			f.phase("failed", "登录已超时，请重试")
		default:
			f.phase("failed", err.Error())
		}
		select {
		case discarded := <-f.response:
			clear(discarded.Values)
		default:
		}
	}()
	return f.snapshot(), nil
}
