package server

import (
	"encoding/json"

	"deepgo/internal/term"
)

type termArgs struct {
	SessionID string          `json:"sessionId"`
	AgentID   string          `json:"agentId"`
	ID        string          `json:"id"`
	Title     string          `json:"title"`
	Request   json.RawMessage `json:"request"`
}

func (a termArgs) session() string {
	if a.AgentID != "" {
		return a.AgentID
	}
	return a.SessionID
}

func (s *Server) terminalCall(method string, raw json.RawMessage) (any, error) {
	var in termArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	session := in.session()
	cwd, err := s.App.SessionCwd(session)
	if err != nil {
		return nil, err
	}
	switch method {
	case "terminal/environment":
		return map[string]any{"cwd": cwd, "maxInputBytes": term.MaxInput, "maxBufferedBytes": 2 << 20,
			"maxCols": term.MaxCols, "maxRows": term.MaxRows, "scrollback": 1000}, nil
	case "terminal/shells":
		return term.Shells(), nil
	case "terminal/list":
		return s.Terminals.List(session), nil
	case "terminal/create":
		var req struct {
			ID        string `json:"id"`
			ShellPath string `json:"shellPath"`
			Cols      int    `json:"cols"`
			Rows      int    `json:"rows"`
		}
		if err := json.Unmarshal(in.Request, &req); err != nil {
			return nil, err
		}
		return s.Terminals.Create(session, req.ID, req.ShellPath, cwd, req.Cols, req.Rows)
	case "terminal/rename":
		return nil, s.Terminals.Rename(session, in.ID, in.Title)
	case "terminal/close":
		s.Terminals.Close(session, in.ID)
		return nil, nil
	case "terminal/handBack":
		return "unavailable", nil
	}
	return s.App.Call(method, raw)
}
