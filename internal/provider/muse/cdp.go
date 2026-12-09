// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"golang.org/x/net/websocket"
)

type cdpRequest struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type cdpEnvelope struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type cdpResponse struct {
	result json.RawMessage
	err    error
}

type cdpSession struct {
	ws      *websocket.Conn
	nextID  atomic.Int64
	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[int64]chan cdpResponse
	closed  bool
	done    chan struct{}
}

func dialCDP(ctx context.Context, wsURL string) (*cdpSession, error) {
	cfg, err := websocket.NewConfig(wsURL, "http://127.0.0.1")
	if err != nil {
		return nil, fmt.Errorf("create cdp websocket config: %w", err)
	}

	type dialOut struct {
		conn *websocket.Conn
		err  error
	}
	ch := make(chan dialOut, 1)
	go func() {
		conn, dialErr := websocket.DialConfig(cfg)
		ch <- dialOut{conn: conn, err: dialErr}
	}()

	var conn *websocket.Conn
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case out := <-ch:
		if out.err != nil {
			return nil, fmt.Errorf("connect cdp websocket: %w", out.err)
		}
		conn = out.conn
	}

	// Allow large base64 media payloads returned by Runtime.evaluate.
	conn.MaxPayloadBytes = 256 << 20

	sess := &cdpSession{
		ws:      conn,
		pending: make(map[int64]chan cdpResponse),
		done:    make(chan struct{}),
	}
	go sess.readLoop()

	return sess, nil
}

func (s *cdpSession) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *cdpSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	err := s.ws.Close()
	<-s.done
	return err
}

func (s *cdpSession) Send(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if params == nil {
		params = map[string]any{}
	}

	id := s.nextID.Add(1)
	respCh := make(chan cdpResponse, 1)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("cdp connection is closed")
	}
	s.pending[id] = respCh
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()

	payload, err := json.Marshal(cdpRequest{ID: id, Method: method, Params: params})
	if err != nil {
		return nil, err
	}

	s.writeMu.Lock()
	sendErr := websocket.Message.Send(s.ws, string(payload))
	s.writeMu.Unlock()
	if sendErr != nil {
		return nil, fmt.Errorf("cdp send %s: %w", method, sendErr)
	}

	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("cdp %s timed out or cancelled: %w", method, ctx.Err())
	case resp := <-respCh:
		return resp.result, resp.err
	}
}

func (s *cdpSession) Evaluate(ctx context.Context, expression string, awaitPromise bool, out any) error {
	raw, err := s.Send(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  awaitPromise,
	})
	if err != nil {
		return err
	}

	var evalResp struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}

	if err := json.Unmarshal(raw, &evalResp); err != nil {
		return fmt.Errorf("unmarshal cdp evaluate result: %w", err)
	}

	if evalResp.ExceptionDetails != nil {
		desc := evalResp.ExceptionDetails.Exception.Description
		if desc == "" {
			desc = evalResp.ExceptionDetails.Text
		}
		return fmt.Errorf("cdp js error: %s", desc)
	}

	if out == nil || len(evalResp.Result.Value) == 0 || string(evalResp.Result.Value) == "undefined" {
		return nil
	}

	return json.Unmarshal(evalResp.Result.Value, out)
}

func (s *cdpSession) readLoop() {
	defer close(s.done)

	for {
		var raw string
		if err := websocket.Message.Receive(s.ws, &raw); err != nil {
			s.failAllPending(errors.New("cdp connection closed"))
			return
		}

		var env cdpEnvelope
		if err := json.Unmarshal([]byte(raw), &env); err != nil || env.ID == 0 {
			continue
		}

		s.mu.Lock()
		ch, ok := s.pending[env.ID]
		if ok {
			delete(s.pending, env.ID)
		}
		s.mu.Unlock()

		if !ok {
			continue
		}

		if env.Error != nil {
			ch <- cdpResponse{err: fmt.Errorf("cdp error (%d): %s", env.Error.Code, env.Error.Message)}
			continue
		}

		ch <- cdpResponse{result: env.Result}
	}
}

func (s *cdpSession) failAllPending(err error) {
	s.mu.Lock()
	s.closed = true
	pending := s.pending
	s.pending = make(map[int64]chan cdpResponse)
	s.mu.Unlock()

	for _, ch := range pending {
		ch <- cdpResponse{err: err}
	}
}
