package browser

import (
	"encoding/json"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/errors"
)

// pageCommandTimeout exceeds the longest that check.html waits for a panel.
const pageCommandTimeout = 45 * time.Second

// Page sends DevTools commands to a session's page, one at a time.
type Page struct {
	conn *websocket.Conn
	last int
	// OnEvent sees the events that arrive while a command runs.
	OnEvent func(method string, params json.RawMessage)
}

// NewPage drives the page behind a connection from Manager.Connect.
func NewPage(conn *websocket.Conn) *Page {
	return &Page{conn: conn}
}

// Call runs a command and decodes its result, unless result is nil.
func (p *Page) Call(method string, params map[string]any, result any) error {
	p.last++
	deadline := time.Now().Add(pageCommandTimeout)
	_ = p.conn.SetWriteDeadline(deadline)
	_ = p.conn.SetReadDeadline(deadline)
	if err := p.conn.WriteJSON(map[string]any{"id": p.last, "method": method, "params": params}); err != nil {
		return errors.Wrap(err, "failed to send a browser command")
	}
	for {
		var message struct {
			ID     int
			Method string
			Params json.RawMessage
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err := p.conn.ReadJSON(&message); err != nil {
			return errors.Wrap(err, "failed to read a browser response")
		}
		switch {
		case message.Method != "":
			if p.OnEvent != nil {
				p.OnEvent(message.Method, message.Params)
			}
			continue
		case message.ID != p.last:
			continue
		case message.Error != nil:
			return errors.Errorf("browser command %s failed: %s", method, message.Error.Message)
		case result == nil:
			return nil
		}
		return errors.Wrap(json.Unmarshal(message.Result, result), "invalid browser response")
	}
}
