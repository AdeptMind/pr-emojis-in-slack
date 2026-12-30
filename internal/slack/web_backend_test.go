package slack

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

const testToken = "test-token"

// slackRequest is what the fake Slack server received.
type slackRequest struct {
	method        string
	path          string
	query         url.Values
	authorization string
	contentType   string
}

// newTestWebBackend returns a WebBackend that talks to a fake Slack server
// answering every request with responseBody, and the requests it received.
func newTestWebBackend(t *testing.T, responseBody string) (*WebBackend, *[]slackRequest) {
	t.Helper()
	requests := &[]slackRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests = append(*requests, slackRequest{
			method:        r.Method,
			path:          r.URL.Path,
			query:         r.URL.Query(),
			authorization: r.Header.Get("Authorization"),
			contentType:   r.Header.Get("Content-Type"),
		})
		_, _ = w.Write([]byte(responseBody))
	}))
	t.Cleanup(server.Close)

	backend := NewWebBackend(testToken)
	backend.baseURL = server.URL
	return backend, requests
}

func assertOnlyRequest(t *testing.T, requests []slackRequest, path string, query url.Values) {
	t.Helper()
	want := []slackRequest{{
		method:        "POST",
		path:          path,
		query:         query,
		authorization: "Bearer " + testToken,
		contentType:   "application/x-www-form-urlencoded",
	}}
	if !reflect.DeepEqual(requests, want) {
		t.Errorf("requests = %+v, want %+v", requests, want)
	}
}

func assertErrorText(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %q, got nil", want)
	}
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
}

// webBackendCalls lists every WebBackend method with the Slack endpoint it
// calls, for the failures all of them report in the same way.
var webBackendCalls = []struct {
	endpoint string
	call     func(*WebBackend) error
}{
	{"conversations.history", func(w *WebBackend) error {
		_, err := w.GetLatestMessages("C1")
		return err
	}},
	{"reactions.get", func(w *WebBackend) error {
		_, err := w.GetReactions("111.222", "C1")
		return err
	}},
	{"reactions.add", func(w *WebBackend) error {
		return w.AddReaction("111.222", "eyes", "C1")
	}},
	{"reactions.remove", func(w *WebBackend) error {
		return w.RemoveReaction("111.222", "eyes", "C1")
	}},
}

func TestNewWebBackend_targets_slack_api(t *testing.T) {
	backend := NewWebBackend(testToken)

	if backend.baseURL != "https://slack.com/api" {
		t.Errorf("baseURL = %q, want %q", backend.baseURL, "https://slack.com/api")
	}
}

func TestWebBackend_returns_error_when_slack_reports_failure(t *testing.T) {
	for _, tt := range webBackendCalls {
		t.Run(tt.endpoint, func(t *testing.T) {
			backend, _ := newTestWebBackend(t, `{"ok":false,"error":"channel_not_found"}`)

			assertErrorText(t, tt.call(backend), "slack "+tt.endpoint+": channel_not_found")
		})
	}
}

func TestWebBackend_returns_error_when_response_is_not_json(t *testing.T) {
	for _, tt := range webBackendCalls {
		t.Run(tt.endpoint, func(t *testing.T) {
			backend, _ := newTestWebBackend(t, `<html>`)

			assertErrorText(t, tt.call(backend),
				"slack "+tt.endpoint+": decode response: invalid character '<' looking for beginning of value")
		})
	}
}

func TestWebBackend_returns_error_when_request_cannot_be_built(t *testing.T) {
	for _, tt := range webBackendCalls {
		t.Run(tt.endpoint, func(t *testing.T) {
			backend := NewWebBackend(testToken)
			backend.baseURL = "://no-scheme"

			assertErrorText(t, tt.call(backend),
				"slack "+tt.endpoint+`: parse "://no-scheme/`+tt.endpoint+`": missing protocol scheme`)
		})
	}
}

func TestWebBackend_returns_error_when_slack_is_unreachable(t *testing.T) {
	for _, tt := range webBackendCalls {
		t.Run(tt.endpoint, func(t *testing.T) {
			server := httptest.NewServer(http.NotFoundHandler())
			server.Close()
			backend := NewWebBackend(testToken)
			backend.baseURL = server.URL

			err := tt.call(backend)

			wantPrefix := "slack " + tt.endpoint + `: Post "` + server.URL + "/" + tt.endpoint + "?"
			if err == nil || !strings.HasPrefix(err.Error(), wantPrefix) {
				t.Errorf("error = %v, want prefix %q", err, wantPrefix)
			}
		})
	}
}

func TestWebBackend_GetLatestMessages_returns_only_messages_in_order(t *testing.T) {
	backend, requests := newTestWebBackend(t, `{"ok":true,"messages":[
		{"type":"message","text":"first","ts":"3.0"},
		{"type":"channel_join","text":"joined","ts":"2.0"},
		{"type":"message","text":"second","ts":"1.0"}
	]}`)

	messages, err := backend.GetLatestMessages("C1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []Message{{Text: "first", Timestamp: "3.0"}, {Text: "second", Timestamp: "1.0"}}
	if !reflect.DeepEqual(messages, want) {
		t.Errorf("messages = %+v, want %+v", messages, want)
	}
	assertOnlyRequest(t, *requests, "/conversations.history", url.Values{"channel": {"C1"}})
}

func TestWebBackend_GetLatestMessages_returns_nil_for_empty_channel(t *testing.T) {
	backend, _ := newTestWebBackend(t, `{"ok":true,"messages":[]}`)

	messages, err := backend.GetLatestMessages("C1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if messages != nil {
		t.Errorf("messages = %+v, want nil", messages)
	}
}

func TestWebBackend_GetReactions_returns_reactions_in_order(t *testing.T) {
	backend, requests := newTestWebBackend(t, `{"ok":true,"type":"message","message":{"reactions":[
		{"name":"eyes","users":["U1","U2"]},
		{"name":"rocket","users":["U3"]}
	]}}`)

	reactions, err := backend.GetReactions("111.222", "C1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []Reaction{
		{Emoji: "eyes", UserIDs: []string{"U1", "U2"}},
		{Emoji: "rocket", UserIDs: []string{"U3"}},
	}
	if !reflect.DeepEqual(reactions, want) {
		t.Errorf("reactions = %+v, want %+v", reactions, want)
	}
	assertOnlyRequest(t, *requests, "/reactions.get",
		url.Values{"channel": {"C1"}, "timestamp": {"111.222"}})
}

func TestWebBackend_GetReactions_ignores_items_that_are_not_messages(t *testing.T) {
	backend, _ := newTestWebBackend(t,
		`{"ok":true,"type":"file","message":{"reactions":[{"name":"eyes","users":["U1"]}]}}`)

	reactions, err := backend.GetReactions("111.222", "C1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reactions != nil {
		t.Errorf("reactions = %+v, want nil", reactions)
	}
}

func TestWebBackend_AddReaction_sends_reaction(t *testing.T) {
	backend, requests := newTestWebBackend(t, `{"ok":true}`)

	if err := backend.AddReaction("111.222", "eyes", "C1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertOnlyRequest(t, *requests, "/reactions.add",
		url.Values{"channel": {"C1"}, "name": {"eyes"}, "timestamp": {"111.222"}})
}

func TestWebBackend_AddReaction_logs_warning_when_already_reacted(t *testing.T) {
	var logOutput bytes.Buffer
	originalOutput, originalFlags := log.Writer(), log.Flags()
	log.SetOutput(&logOutput)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(originalOutput)
		log.SetFlags(originalFlags)
	})
	backend, _ := newTestWebBackend(t, `{"ok":false,"error":"already_reacted"}`)

	if err := backend.AddReaction("111.222", "eyes", "C1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := "Warning: Message 111.222 already has emoji eyes in channel C1\n"
	if logOutput.String() != want {
		t.Errorf("log = %q, want %q", logOutput.String(), want)
	}
}

func TestWebBackend_RemoveReaction_sends_reaction(t *testing.T) {
	backend, requests := newTestWebBackend(t, `{"ok":true}`)

	if err := backend.RemoveReaction("111.222", "eyes", "C1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertOnlyRequest(t, *requests, "/reactions.remove",
		url.Values{"channel": {"C1"}, "name": {"eyes"}, "timestamp": {"111.222"}})
}
