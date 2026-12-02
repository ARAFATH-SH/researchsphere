//go:build integration

// End-to-end tests of the writing assistant (AI-7.1, AI-7.2, AI-8.1 to AI-8.6, NFR-9.2,
// NFR-10.2; slice 26) through the real router, usecases and PostgreSQL, with a compile played
// by the test on the internal listener and a fake language model that records every prompt.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	assistantdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/config"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/testenv"
)

// recordingModel answers like a model and keeps every prompt it was sent.
type recordingModel struct {
	mu      sync.Mutex
	prompts []assistantdomain.Prompt
}

func (m *recordingModel) Complete(_ context.Context, p assistantdomain.Prompt) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prompts = append(m.prompts, p)
	if p.JSON {
		return `{"explanation": "\\badcommand is not defined. Did you mean \\textbf?", "fix": {"fromLine": 15, "toLine": 15, "replacement": "\\textbf{bold}"}}`, nil
	}
	return "graph learning, robustness, <a href=\"https://evil.example\">click</a>", nil
}

func (m *recordingModel) last() assistantdomain.Prompt {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.prompts[len(m.prompts)-1]
}

func (m *recordingModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.prompts)
}

// assistantMain is a main.tex of 30 lines whose line 15 holds the error.
func assistantMain(line15 string) string {
	var b strings.Builder
	b.WriteString("\\documentclass{article}\n% PREAMBLE-COMMENT\n\\usepackage{PREAMBLE-PACKAGE}\n\\begin{document}\n")
	for n := 5; n <= 30; n++ {
		switch n {
		case 15:
			b.WriteString(line15 + "\n")
		case 30:
			b.WriteString("\\end{document}\n")
		default:
			fmt.Fprintf(&b, "Body line %d. %% BODY-COMMENT\n", n)
		}
	}
	return b.String()
}

const assistantSecret = "APPENDIX-ONLY-TEXT-91c2"

func TestAssistantEndToEnd(t *testing.T) {
	model := &recordingModel{}
	e := newMediaEnvOnPool(t, testenv.DB(t), "", "", envOptions{assistantModel: model, assistantCfg: config.Assistant{
		Enabled: true, ProviderName: "Test Provider", Model: "test-model", DailyLimit: 3,
		DraftInputTokens: config.DefaultAssistantDraftInputTokens, MaxOutputTokens: config.DefaultAssistantMaxOutputTokens,
	}})
	owner, editor, viewer, pid, mainID := e.collabProject(t)
	stranger := e.projectUser(t)
	path := "/api/v1/projects/" + pid
	compiled := assistantMain(`\badcommand{bold}`)
	if code, body := e.json(t, editor, http.MethodPut, path+"/files/"+mainID+"/content",
		fmt.Sprintf(`{"content":%q,"version":1}`, compiled)); code != http.StatusOK {
		t.Fatalf("save main.tex: %d %v", code, body)
	}
	if code, body := e.json(t, editor, http.MethodPost, path+"/files",
		fmt.Sprintf(`{"path":"appendix.tex","kind":"text","content":%q}`, assistantSecret)); code != http.StatusCreated {
		t.Fatalf("appendix: %d %v", code, body)
	}

	// A failed compile: the worker reads the files, then an editor keeps typing before the
	// compile finishes. The explanation must use the lines that were compiled.
	e.workerAlive(t)
	code, job := e.json(t, editor, http.MethodPost, compilesPath(pid), "")
	if code != http.StatusAccepted {
		t.Fatalf("start: %d %v", code, job)
	}
	compileID := job["id"].(string)
	e.claim(t)
	e.sourceTar(t, compileID)
	if code, body := e.json(t, editor, http.MethodPut, path+"/files/"+mainID+"/content",
		fmt.Sprintf(`{"content":%q,"version":2}`, assistantMain(`typed after the compile`))); code != http.StatusOK {
		t.Fatalf("save again: %d %v", code, body)
	}
	log := "This is pdfTeX\n(./main.tex\n./main.tex:15: Undefined control sequence.\nl.15 \\badcommand\n)\n"
	if code := e.finish(t, compileID, map[string]any{"outcome": "completed", "exitCode": 1, "durationMs": 800, "log": log, "bibtexLog": ""}); code != http.StatusNoContent {
		t.Fatalf("finish: %d", code)
	}
	explain := compilesPath(pid) + "/" + compileID + "/explain"

	// AI-8.3: nothing is sent before the user accepts the notice.
	code, body := e.json(t, editor, http.MethodGet, "/api/v1/me/assistant-consent", "")
	if code != http.StatusOK || body["accepted"] != false || body["available"] != true || body["provider"] != "Test Provider" ||
		!strings.Contains(body["notice"].(string), "Test Provider") {
		t.Fatalf("consent: %d %v", code, body)
	}
	version, _ := body["noticeVersion"].(string)
	if len(version) != 32 {
		t.Fatalf("noticeVersion = %v", body["noticeVersion"])
	}
	code, body = e.json(t, editor, http.MethodPost, explain, "")
	wantError(t, "before consent", code, body, http.StatusForbidden, "consent_required")
	code, body = e.json(t, editor, http.MethodPost, "/api/v1/me/assistant-consent", `{"noticeVersion":"ffffffffffffffffffffffffffffffff"}`)
	wantError(t, "old notice", code, body, http.StatusConflict, "notice_changed")
	for _, u := range []string{editor, owner, viewer, stranger} {
		if code, body := e.json(t, u, http.MethodPost, "/api/v1/me/assistant-consent", `{"noticeVersion":"`+version+`"}`); code != http.StatusOK || body["accepted"] != true {
			t.Fatalf("accept: %d %v", code, body)
		}
	}
	if model.count() != 0 {
		t.Fatal("the model was called before anyone asked")
	}

	// SRS 2.3: editors and the owner; a viewer may not; a non-member does not see the
	// project; an unverified session is refused before anything else.
	code, body = e.json(t, viewer, http.MethodPost, explain, "")
	wantError(t, "viewer", code, body, http.StatusForbidden, "forbidden")
	code, body = e.json(t, stranger, http.MethodPost, explain, "")
	wantError(t, "non-member", code, body, http.StatusNotFound, "not_found")
	if rec := e.sendRole(t, editor, "researcher", false, http.MethodPost, explain, ""); rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), "email_not_verified") {
		t.Errorf("unverified: %d %s", rec.Code, rec.Body)
	}
	code, body = e.json(t, editor, http.MethodPost, compilesPath(pid)+"/"+e.randomUUID(t)+"/explain", "")
	wantError(t, "unknown compile", code, body, http.StatusNotFound, "not_found")
	if model.count() != 0 {
		t.Fatal("a refused request reached the model")
	}

	// AI-7.1, AI-7.2: the explanation, from the error, the file name and the 20 lines.
	code, body = e.json(t, editor, http.MethodPost, explain, "")
	if code != http.StatusOK || body["label"] != "AI-generated" || body["model"] != "test-model" ||
		!strings.Contains(body["explanation"].(string), "is not defined") {
		t.Fatalf("explain: %d %v", code, body)
	}
	lines := strings.Split(compiled, "\n")
	var want strings.Builder
	want.WriteString("File: main.tex\nError: Undefined control sequence.\nError line: 15\nLines 5-24:\n<<<DOCUMENT\n")
	for n := 5; n <= 24; n++ {
		fmt.Fprintf(&want, "%d| %s\n", n, lines[n-1])
	}
	want.WriteString("DOCUMENT>>>\n")
	if got := model.last().User; got != want.String() {
		t.Errorf("sent =\n%s\nwant\n%s", got, want.String())
	}
	if p := model.last(); strings.Contains(p.User+p.System, assistantSecret) || strings.Contains(p.User, "typed after") ||
		strings.Contains(p.User, pid) || strings.Contains(p.User, editor) {
		t.Errorf("the prompt holds more than the window: %q", p.User)
	}
	fix, _ := body["suggestedFix"].(map[string]any)
	if fix == nil || fix["file"] != "main.tex" || fix["fromLine"] != float64(15) || fix["toLine"] != float64(15) ||
		fix["original"] != `\badcommand{bold}` || fix["replacement"] != `\textbf{bold}` {
		t.Errorf("fix = %v", body["suggestedFix"])
	}
	explainID := body["requestId"].(string)

	// AI-8.1, AI-8.2: a draft from the main file only, without comments and preamble.
	code, body = e.json(t, owner, http.MethodPost, path+"/assistant/drafts", `{"kind":"keywords"}`)
	if code != http.StatusOK || body["label"] != "AI-generated" || body["kind"] != "keywords" {
		t.Fatalf("draft: %d %v", code, body)
	}
	if kw, _ := json.Marshal(body["keywords"]); string(kw) != `["graph learning","robustness","click"]` {
		t.Errorf("keywords = %s (plain text only)", kw)
	}
	sent := model.last().User
	for _, never := range []string{assistantSecret, "PREAMBLE", "BODY-COMMENT", "documentclass"} {
		if strings.Contains(sent, never) {
			t.Errorf("the draft sent %q", never)
		}
	}
	if !strings.Contains(sent, "Body line 5.") || !strings.Contains(sent, "typed after the compile") {
		t.Errorf("the draft did not send the main file's current body: %q", sent)
	}
	var mainAfter string
	if err := e.pool.QueryRow(t.Context(), "SELECT content FROM project_files WHERE id = $1", mainID).Scan(&mainAfter); err != nil ||
		strings.Contains(mainAfter, "graph learning") {
		t.Errorf("a draft was written into the document: %v", err)
	}

	// AI-8.6: the outcome, the requester's only, once.
	code, body = e.json(t, owner, http.MethodPost, "/api/v1/assistant/requests/"+explainID+"/outcome", `{"outcome":"accepted"}`)
	wantError(t, "another user's outcome", code, body, http.StatusNotFound, "not_found")
	if code, body := e.json(t, editor, http.MethodPost, "/api/v1/assistant/requests/"+explainID+"/outcome", `{"outcome":"edited"}`); code != http.StatusNoContent {
		t.Fatalf("outcome: %d %v", code, body)
	}
	code, body = e.json(t, editor, http.MethodPost, "/api/v1/assistant/requests/"+explainID+"/outcome", `{"outcome":"rejected"}`)
	wantError(t, "second outcome", code, body, http.StatusConflict, "outcome_recorded")

	// The log: kind, status, model, timing and outcome; no text of either side.
	rows, err := e.pool.Query(t.Context(), "SELECT kind::text, status, model, provider, latency_ms IS NOT NULL, coalesce(outcome, ''), to_jsonb(r)::text FROM assistant_requests r ORDER BY created_at")
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for rows.Next() {
		var kind, status, mdl, prov, outcome, raw string
		var timed bool
		if err := rows.Scan(&kind, &status, &mdl, &prov, &timed, &outcome, &raw); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, kind+":"+outcome)
		if status != "succeeded" || mdl != "test-model" || prov != "Test Provider" || !timed {
			t.Errorf("row %s %s %s %s %v", kind, status, mdl, prov, timed)
		}
		for _, text := range []string{"badcommand", "Undefined", "graph learning", "Body line", "textbf"} {
			if strings.Contains(raw, text) {
				t.Errorf("the log holds %q: %s", text, raw)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(kinds, ",") != "explain_error:edited,draft_keywords:" {
		t.Errorf("logged %v", kinds)
	}

	// AI-8.5 (limit 3 here): the third request passes, the fourth is refused before the model.
	if code, body := e.json(t, editor, http.MethodPost, path+"/assistant/drafts", `{"kind":"title"}`); code != http.StatusOK {
		t.Fatalf("third: %d %v", code, body)
	}
	code, body = e.json(t, editor, http.MethodGet, "/api/v1/me/assistant", "")
	if code != http.StatusOK || body["used"] != float64(2) || body["remaining"] != float64(1) || body["limit"] != float64(3) || body["consented"] != true {
		t.Errorf("status: %d %v", code, body)
	}
	if code, body := e.json(t, editor, http.MethodPost, path+"/assistant/drafts", `{"kind":"abstract"}`); code != http.StatusOK {
		t.Fatalf("third for the editor: %d %v", code, body)
	}
	calls := model.count()
	rec := e.sendRole(t, editor, "researcher", true, http.MethodPost, path+"/assistant/drafts", `{"kind":"abstract"}`)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), `"resetsAt"`) {
		t.Errorf("over the limit: %d %s", rec.Code, rec.Body)
	}
	if model.count() != calls {
		t.Error("a request over the limit reached the model")
	}

	// Withdrawal: asked again.
	if rec := e.sendRole(t, editor, "researcher", true, http.MethodDelete, "/api/v1/me/assistant-consent", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("withdraw: %d %s", rec.Code, rec.Body)
	}
	code, body = e.json(t, editor, http.MethodPost, explain, "")
	wantError(t, "after withdrawal", code, body, http.StatusForbidden, "consent_required")
}

// NFR-10.2: with no model configured the assistant says so and the rest works.
func TestAssistantUnavailable(t *testing.T) {
	e := newMediaEnv(t)
	owner, _, _, pid, _ := e.collabProject(t)
	code, body := e.json(t, owner, http.MethodGet, "/api/v1/me/assistant-consent", "")
	if code != http.StatusOK || body["available"] != false || body["accepted"] != false {
		t.Errorf("consent: %d %v", code, body)
	}
	code, body = e.json(t, owner, http.MethodPost, "/api/v1/me/assistant-consent", `{"noticeVersion":"0123456789abcdef0123456789abcdef"}`)
	wantError(t, "accept", code, body, http.StatusServiceUnavailable, "assistant_unavailable")
	code, body = e.json(t, owner, http.MethodPost, "/api/v1/projects/"+pid+"/assistant/drafts", `{"kind":"title"}`)
	wantError(t, "draft", code, body, http.StatusServiceUnavailable, "assistant_unavailable")
	code, body = e.json(t, owner, http.MethodPost, compilesPath(pid)+"/"+e.randomUUID(t)+"/explain", "")
	wantError(t, "explain", code, body, http.StatusServiceUnavailable, "assistant_unavailable")
	if code, body := e.json(t, owner, http.MethodGet, "/api/v1/me/assistant", ""); code != http.StatusOK || body["available"] != false {
		t.Errorf("status: %d %v", code, body)
	}
	var n int
	if err := e.pool.QueryRow(t.Context(), "SELECT count(*) FROM assistant_requests").Scan(&n); err != nil || n != 0 {
		t.Errorf("requests logged: %d %v", n, err)
	}
	// The rest of the workspace is untouched: a compile still queues.
	e.workerAlive(t)
	if code, body := e.json(t, owner, http.MethodPost, compilesPath(pid), ""); code != http.StatusAccepted {
		t.Errorf("compile: %d %v", code, body)
	}
}
