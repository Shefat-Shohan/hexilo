package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func fakeOpenAI(t *testing.T, handler func(w http.ResponseWriter, body map[string]any)) *OpenAI {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("bad request: %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		handler(w, body)
	}))
	t.Cleanup(srv.Close)
	o, err := NewOpenAI(OpenAIConfig{APIKey: "test-key", BaseURL: srv.URL, QueenEffort: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

const okResponse = `{"model":"gpt-5-2025-08-07","choices":[{"finish_reason":"stop","message":{"content":"{\"ok\":true}","refusal":null}}],
	"usage":{"prompt_tokens":1200,"completion_tokens":300,"prompt_tokens_details":{"cached_tokens":1024}}}`

func TestOpenAIComplete(t *testing.T) {
	var got map[string]any
	o := fakeOpenAI(t, func(w http.ResponseWriter, body map[string]any) {
		got = body
		io.WriteString(w, okResponse)
	})
	schema := map[string]any{"type": "object"}
	resp, err := o.Complete(context.Background(), Request{Role: RoleQueen, System: "sys", Prompt: "hi", Schema: schema})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != `{"ok":true}` || resp.Model != "gpt-5-2025-08-07" {
		t.Fatalf("resp: %+v", resp)
	}
	// Cached tokens are split out of prompt_tokens.
	if resp.Usage.InputTokens != 176 || resp.Usage.CacheReadTokens != 1024 || resp.Usage.OutputTokens != 300 {
		t.Fatalf("usage: %+v", resp.Usage)
	}
	msgs := got["messages"].([]any)
	if got["model"] != "gpt-5" || got["reasoning_effort"] != "medium" || len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" {
		t.Fatalf("request: %v", got)
	}
	rf := got["response_format"].(map[string]any)
	if rf["type"] != "json_schema" || rf["json_schema"].(map[string]any)["strict"] != true {
		t.Fatalf("response_format: %v", rf)
	}
	// Dated model id is priced as its base model.
	cost, known := Cost(resp.Model, resp.Usage)
	want := (176*1.25 + 300*10.0 + 1024*0.125) / 1e6
	if !known || math.Abs(cost-want) > 1e-12 {
		t.Fatalf("cost = %v (known %v), want %v", cost, known, want)
	}
}

func TestOpenAIRefusalAndTruncation(t *testing.T) {
	cases := map[string]struct {
		body string
		want error
	}{
		"refusal": {`{"choices":[{"finish_reason":"stop","message":{"content":null,"refusal":"I can't help"}}],"usage":{}}`, ErrRefused},
		"length":  {`{"choices":[{"finish_reason":"length","message":{"content":"{\"ok\":"}}],"usage":{}}`, ErrTruncated},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			o := fakeOpenAI(t, func(w http.ResponseWriter, _ map[string]any) { io.WriteString(w, tc.body) })
			if _, err := o.Complete(context.Background(), Request{Role: RoleQueen, Prompt: "x"}); !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestOpenAIRetriesThenFails(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for retry backoff")
	}
	var calls atomic.Int32
	o := fakeOpenAI(t, func(w http.ResponseWriter, _ map[string]any) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"message":"slow down","type":"rate_limit"}}`)
			return
		}
		io.WriteString(w, okResponse)
	})
	if _, err := o.Complete(context.Background(), Request{Role: RoleQueen, Prompt: "x"}); err != nil || calls.Load() != 2 {
		t.Fatalf("want success on retry, got err=%v calls=%d", err, calls.Load())
	}

	calls.Store(0)
	o = fakeOpenAI(t, func(w http.ResponseWriter, _ map[string]any) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota"}}`)
	})
	_, err := o.Complete(context.Background(), Request{Role: RoleQueen, Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "quota") || calls.Load() != 1 {
		t.Fatalf("quota errors must not be retried: err=%v calls=%d", err, calls.Load())
	}
}

func TestNewOpenAIRequiresKey(t *testing.T) {
	if _, err := NewOpenAI(OpenAIConfig{}); err == nil {
		t.Fatal("want error without key")
	}
}

func TestSetPrices(t *testing.T) {
	if err := SetPrices("my-model=1/2/0.5, other=3/4"); err != nil {
		t.Fatal(err)
	}
	if p, ok := PriceFor("my-model"); !ok || p.Input != 1 || p.Output != 2 || p.CacheRead != 0.5 {
		t.Fatalf("got %+v", p)
	}
	for _, bad := range []string{"x", "x=1", "x=a/b", "x=-1/2"} {
		if err := SetPrices(bad); err == nil {
			t.Errorf("SetPrices(%q) accepted", bad)
		}
	}
}

func TestOpenAIImages(t *testing.T) {
	var got map[string]any
	o := fakeOpenAI(t, func(w http.ResponseWriter, body map[string]any) {
		got = body
		io.WriteString(w, okResponse)
	})
	_, err := o.Complete(context.Background(), Request{Role: RoleBee, Prompt: "look",
		Images: []Image{{MIME: "image/png", Data: []byte{1, 2, 3}, Label: "The design:"}}})
	if err != nil {
		t.Fatal(err)
	}
	msgs := got["messages"].([]any)
	parts := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
	if len(parts) != 3 || parts[1].(map[string]any)["text"] != "The design:" ||
		parts[2].(map[string]any)["image_url"].(map[string]any)["url"] != "data:image/png;base64,AQID" {
		t.Fatalf("parts: %v", parts)
	}
}
