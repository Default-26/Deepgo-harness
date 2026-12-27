package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTarget(t *testing.T) {
	for _, c := range []struct{ format, base, want string }{
		{OpenAI, "https://a.test", "https://a.test/v1/chat/completions"},
		{OpenAI, "https://a.test/api/chat/completions/", "https://a.test/api/chat/completions"},
		{OpenAI, "https://a.test/openai/deployments/d?api-version=1", "https://a.test/openai/deployments/d/chat/completions?api-version=1"},
	} {
		if got := (&Client{Format: c.format, BaseURL: c.base}).target("/chat/completions"); got != c.want {
			t.Errorf("%s: %s", c.base, got)
		}
	}
	for _, base := range []string{"https://a.test/anthropic", "https://a.test/anthropic/v1", "https://a.test/anthropic/v1/messages"} {
		if got := (&Client{BaseURL: base}).target("/messages"); got != "https://a.test/anthropic/v1/messages" {
			t.Errorf("%s: %s", base, got)
		}
	}
}

func TestModelLists(t *testing.T) {
	for _, raw := range []string{`{"data":[{"id":"m"}]}`, `{"models":[{"name":"m"}]}`, `[{"id":"m","name":"M"}]`} {
		if ids, err := modelIDs([]byte(raw)); err != nil || len(ids) != 1 || ids[0] != "m" {
			t.Errorf("%s: %v %v", raw, ids, err)
		}
	}
}

// Every format must also work with a service that does not stream.
func TestPlainJSONReplies(t *testing.T) {
	for format, reply := range map[string]string{
		OpenAI:    `{"choices":[{"message":{"content":"Hi","tool_calls":[{"id":"a","function":{"name":"ls","arguments":"{\"p\":1}"},"extra_content":{"google":{"thought_signature":"s"}}}]}}]}`,
		Anthropic: `{"content":[{"type":"text","text":"Hi"},{"type":"tool_use","id":"a","name":"ls","input":{"p":1}}],"stop_reason":"tool_use"}`,
		Responses: `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Hi"}]},{"type":"function_call","call_id":"a","name":"ls","arguments":"{\"p\":1}"}]}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Api-Key") != "h" {
				http.Error(w, "no header", 401)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			io.WriteString(w, reply)
		}))
		c := &Client{Format: format, BaseURL: srv.URL, Headers: map[string]string{"api-key": "h"}}
		res, err := c.Stream(context.Background(), Request{Model: "m", MaxTokens: 10}, func(map[string]any) {})
		srv.Close()
		if err != nil || res.Finish != "tool-calls" || len(res.Blocks) != 2 || res.Blocks[0].Text != "Hi" ||
			res.Blocks[1].ID != "a" || res.Blocks[1].Arguments != `{"p":1}` {
			t.Errorf("%s: %v %s %+v", format, err, res.Finish, res.Blocks)
			continue
		}
		if format == OpenAI {
			sent, _ := json.Marshal(openAIMessages("", []Message{{Role: "assistant", Blocks: res.Blocks}}))
			if !strings.Contains(string(sent), `"thought_signature":"s"`) {
				t.Error("extra_content was not sent back: " + string(sent))
			}
		}
	}
}

func TestResponsesStream(t *testing.T) {
	var events []string
	for _, e := range []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","call_id":"c","name":"ls"}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","arguments":"{}"}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":2}}}`,
	} {
		events = append(events, "data: "+e)
	}
	res, err := parseResponses(strings.NewReader(strings.Join(events, "\n\n")), func(map[string]any) {})
	if err != nil || res.Finish != "tool-calls" || res.Blocks[0].Arguments != "{}" || res.Usage.TotalTokens != 5 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestModelWithoutTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), `"tools"`) {
			http.Error(w, `{"error":"registry.ollama.ai/library/x does not support tools"}`, 400)
			return
		}
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer srv.Close()
	c := &Client{Format: OpenAI, BaseURL: srv.URL}
	res, err := c.Stream(context.Background(), Request{Model: "x", Tools: []Tool{{Name: "ls"}}}, func(map[string]any) {})
	if err != nil || res.Blocks[0].Text != "ok" {
		t.Fatalf("%v %+v", err, res)
	}
}
