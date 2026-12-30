package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"deepgo/internal/llm"
	"deepgo/internal/tools"
)

const subagentSteps = 40

var subagentTool = llm.Tool{Name: "subagent", Description: "Give a self-contained task to a helper agent with its own fresh context; only its final report comes back. " +
	"Use it for broad searches or independent parts of a large job. Several calls in one reply run at the same time.",
	Parameters: map[string]any{"type": "object", "required": []string{"description", "prompt"}, "properties": map[string]any{
		"description":       map[string]any{"type": "string", "description": "The task in 3-6 words."},
		"prompt":            map[string]any{"type": "string", "description": "Everything the helper needs to know; it sees none of this conversation."},
		"run_in_background": map[string]any{"type": "boolean", "description": "Go on without waiting; read the report later with agent_output."},
	}}}

// helper is what one subagent needs, gathered while mu is held.
type helper struct {
	request llm.Request
	client  *llm.Client
	env     tools.Env
	cwd     string
	search  Search
	approve func(context.Context, string, string) (bool, error) // nil with full access
	inbox   <-chan string                                       // messages to a background helper
	parent  string                                              // session that started it
	sel     Selection
	name    string // its id in the team; a foreground helper goes by its label
}

func (a *App) runSubagent(ctx context.Context, h helper, raw string) (report string, err error) {
	var in struct {
		Prompt      string `json:"prompt"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil || strings.TrimSpace(in.Prompt) == "" {
		return "", errors.New("a prompt is required")
	}
	req := h.request
	req.System += "\n\nYou are a helper agent. Do the task, then reply with a complete report. You cannot ask questions."
	req.Messages = []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: "text", Text: in.Prompt}}}}
	label := clip(cmp.Or(strings.TrimSpace(in.Description), strings.Join(strings.Fields(in.Prompt), " ")), 60)
	ctx, log := a.startChild(ctx, h.parent, label, in.Prompt)
	defer func() { log.finish(ctx, err) }()
	var files tools.Files
	h.env.Files = &files
	var last string
	for step := 1; step <= subagentSteps; step++ {
		res, err := h.client.Stream(ctx, req, func(map[string]any) {})
		if err != nil {
			return "", err
		}
		req.Messages = append(req.Messages, llm.Message{Role: "assistant", Blocks: res.Blocks})
		log.assistant(step, h.sel, res)
		last = ""
		var calls []llm.Block
		for _, b := range res.Blocks {
			switch b.Type {
			case "text":
				last += b.Text
			case "tool-call":
				calls = append(calls, b)
			}
		}
		// Messages sent meanwhile are read before going on or finishing.
		var mail []llm.Message
		for len(h.inbox) > 0 {
			mail = append(mail, llm.Message{Role: "user", Blocks: []llm.Block{{Type: "text", Text: "Message from " + <-h.inbox}}})
		}
		if len(calls) == 0 && len(mail) > 0 {
			req.Messages = append(req.Messages, mail...)
			log.mail(mail)
			continue
		}
		if len(calls) == 0 {
			if last == "" {
				return "", errors.New("the helper returned no report")
			}
			return last, nil
		}
		for len(calls) > 0 {
			n := 1
			for tools.Parallel(calls[0].Name) && n < len(calls) && n < maxParallel && tools.Parallel(calls[n].Name) {
				n++
			}
			results := make([]llm.Message, n)
			log.calls(calls[:n])
			var wg sync.WaitGroup
			for i, call := range calls[:n] {
				wg.Go(func() {
					out, err := "", ctx.Err()
					switch {
					case err != nil:
					case isTeamTool(call.Name) || call.Name == agentSendTool.Name:
						out, err = a.memberCall(h, label, call)
					case call.Name == skillTool.Name:
						out, err = a.loadSkill(h.cwd, call.Arguments)
					case strings.HasPrefix(call.Name, "mcp__"):
						out, err = a.callMCP(ctx, call.Name, call.Arguments, h.approve)
					case call.Name == searchTool.Name:
						out, err = webSearch(ctx, h.search, call.Arguments)
					default:
						out, err = tools.Run(ctx, h.env, call.Name, call.Arguments)
					}
					if err != nil {
						out = strings.TrimPrefix(out+"\nError: "+err.Error(), "\n")
					}
					results[i] = llm.Message{Role: "tool", ToolCallID: call.ID, IsError: err != nil,
						Blocks: []llm.Block{{Type: "text", Text: out}}}
				})
			}
			wg.Wait()
			req.Messages = append(req.Messages, results...)
			log.results(results)
			calls = calls[n:]
		}
		req.Messages = append(req.Messages, mail...)
		log.mail(mail)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	return "", fmt.Errorf("the helper stopped after %d steps without finishing. Last words: %s", subagentSteps, clip(last, 2000))
}

func inBackground(raw string) bool {
	var in struct {
		Background bool `json:"run_in_background"`
	}
	json.Unmarshal([]byte(raw), &in)
	return in.Background
}

// memberCall runs a team tool for a helper.
func (a *App) memberCall(h helper, label string, call llm.Block) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	root := a.sessions[h.parent]
	if root == nil || !teamEnabled(root) {
		return "", errors.New("Agent Teams is off for this session")
	}
	name := cmp.Or(h.name, label)
	if call.Name == agentSendTool.Name {
		var in struct {
			ID   string `json:"agent_id"`
			Text string `json:"message"`
		}
		if err := json.Unmarshal([]byte(call.Arguments), &in); err != nil {
			return "", err
		}
		return a.teamMessage(root, name, in.ID, in.Text)
	}
	return a.teamTool(root, name, name, call.Name, call.Arguments)
}
