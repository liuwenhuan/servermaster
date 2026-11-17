package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// Client talks to the control socket. Every request uses a connection of its own, so the app can be restarted
// between requests; cancelling the context of a request closes its connection, which cancels the call in the app.
type Client struct {
	Path  string
	Token string
	// Channel is "cli" for the command line; empty means the MCP server.
	Channel string
}

// NewClient makes a client; it connects when it is used.
func NewClient(path, token string) *Client { return &Client{Path: path, Token: token} }

// Dial makes a client and checks that the app answers: the error says "ServerMaster is not running" otherwise.
func Dial(path string) (*Client, error) {
	c := NewClient(path, "")
	conn, err := c.connect(context.Background())
	if err != nil {
		return nil, err
	}
	conn.Close()
	return c, nil
}

func (c *Client) connect(ctx context.Context) (net.Conn, error) {
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "unix", c.Path)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrNotRunning
	}
	return conn, nil
}

func (c *Client) do(ctx context.Context, r Request) (json.RawMessage, error) {
	conn, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	r.Token, r.Channel = c.Token, c.Channel
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := json.NewEncoder(conn).Encode(r); err != nil {
		return nil, c.fail(ctx, err)
	}
	line, err := bufio.NewReaderSize(conn, 1<<16).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		if errors.Is(err, io.EOF) && ctx.Err() == nil {
			return nil, errors.New("ServerMaster closed the connection")
		}
		return nil, c.fail(ctx, err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("bad answer from ServerMaster: %w", err)
	}
	if !resp.OK {
		if resp.Error == nil {
			return nil, errors.New("ServerMaster refused the request")
		}
		return nil, resp.Error
	}
	return resp.Result, nil
}

func (c *Client) fail(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Call runs the action ("domain.op") with JSON arguments.
func (c *Client) Call(ctx context.Context, action string, args json.RawMessage) (Result, error) {
	raw, err := c.do(ctx, Request{Op: "call", Action: action, Args: args})
	if err != nil {
		return Result{}, err
	}
	var res Result
	return res, json.Unmarshal(raw, &res)
}

// List returns the actions the app offers.
func (c *Client) List(ctx context.Context) ([]ActionInfo, error) {
	raw, err := c.do(ctx, Request{Op: "list"})
	if err != nil {
		return nil, err
	}
	var l []ActionInfo
	return l, json.Unmarshal(raw, &l)
}

// Describe returns the documentation of one action.
func (c *Client) Describe(ctx context.Context, action string) (map[string]any, error) {
	raw, err := c.do(ctx, Request{Op: "describe", Action: action})
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(raw, &m)
}

// CodeOf is the protocol error code of err ("" when it is not one from the app).
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
