package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAIStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "bad request", 401)
			return
		}
		for _, e := range []string{
			`{"choices":[{"delta":{"reasoning_content":"hm"}}]}`,
			`{"choices":[{"delta":{"content":"Hi"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{\"p\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"name":"ls"}}]},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":4}}}`,
			`[DONE]`,
		} {
			w.Write([]byte("data: " + e + "\n\n"))
		}
	}))
	defer srv.Close()
	c := &Client{Format: OpenAI, BaseURL: srv.URL, APIKey: "k"}
	res, err := c.Stream(context.Background(), Request{Model: "m"}, func(map[string]any) {})
	if err != nil {
		t.Fatal(err)
	}
	if res.Finish != "tool-calls" || len(res.Blocks) != 4 || res.Blocks[1].Text != "Hi" ||
		res.Blocks[2].Arguments != `{"p":1}` || res.Blocks[3].ID == "" || res.Blocks[3].Arguments != "{}" {
		t.Fatalf("%s %+v", res.Finish, res.Blocks)
	}
	if res.Usage.InputTokens != 6 || res.Usage.CacheReadTokens != 4 || res.Usage.TotalTokens != 15 {
		t.Fatalf("%+v", res.Usage)
	}
}

func TestOpenAICutStream(t *testing.T) {
	_, err := parseOpenAI(strings.NewReader(`data: {"choices":[{"delta":{"content":"x"}}]}`+"\n"), func(map[string]any) {})
	if err != errCut {
		t.Fatal(err)
	}
}
