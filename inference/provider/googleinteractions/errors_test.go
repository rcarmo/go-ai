package googleinteractions

import (
	"encoding/json"
	"net/http"
	"testing"
)

// pi v1.9.1 packages/ai/test/google-interactions-errors.test.ts:36–148.
func TestV191ClassifyInteractionsError(t *testing.T) {
	const model = "gemini-4-hydrogen"
	const allowance = "You've reached your monthly Google AI Ultra allowance in third-party apps. Switch to a Gemini API key (https://aistudio.google.com/apikey) or wait for it to reset."
	const guide = "Learn more: https://ai.dev/connect"
	const reached = "Monthly Google AI Ultra allowance reached"
	const keyHint = "Use a Gemini API key until then. " + guide
	const unavailable = " is not available on the Google AI Ultra plan. Choose another model."
	const notOnPlan = model + unavailable
	const signIn = "Run /login to sign in again."
	const disabled = "The Google AI Ultra plan is currently unavailable in Pi."
	const ineligible = "Your Google account does not have an eligible Google AI Ultra plan. Upgrade at https://ai.dev/ultra, or use a Gemini API key."
	body := func(message string) string {
		data, _ := json.Marshal(message)
		return `{"error":{"message":` + string(data) + `}}`
	}
	quota := func(id, value string) string {
		return `{"error":{"message":"Resource exhausted.","details":[{"@type":"type.googleapis.com/google.rpc.QuotaFailure","violations":[{"quotaId":"` + id + `","quotaValue":"` + value + `"}]}]}}`
	}
	reason := func(reason string) string {
		return `[{"error":{"code":403,"message":"Permission denied.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"` + reason + `"}]}}]`
	}
	for _, tc := range []struct {
		name                  string
		status                int
		body, after, id, want string
		final                 bool
	}{
		{"allowance with reset", 429, body(allowance), "1050000", model, "429 " + allowance + " Resets in 12d 3h. " + guide, true},
		{"allowance short default", 429, body(allowance), "30", model, "429 " + allowance + " " + guide, true},
		{"monthly violation", 429, quota("GenerateTokensPer30DaysPerUser", "1000000"), "", model, "429 Resource exhausted. " + reached + ". " + keyHint, true},
		{"sanitised monthly", 429, body("Rate limit exceeded (usage per month)"), "", model, "429 Rate limit exceeded (usage per month) " + reached + ". " + keyHint, true},
		{"long retry-after", 429, body("Too many requests."), "19104", model, "429 Too many requests. " + reached + " (resets in 5h 19m). " + keyHint, true},
		{"zero quota", 429, quota("GenerateRequestsPerMinutePerUserPerModel", "0"), "", model, "429 Resource exhausted. " + notOnPlan, true},
		{"zero token limit", 429, body("Rate limit exceeded for model gemini-4-argon (limit: 0 tokens per day)"), "", model, "429 Rate limit exceeded for model gemini-4-argon (limit: 0 tokens per day) " + notOnPlan, true},
		{"upgrade only", 429, body("Quota exceeded. Please upgrade your tier."), "", model, "429 Quota exceeded. Please upgrade your tier. " + notOnPlan, true},
		{"per-minute", 429, body("Too many requests."), "", model, "429 Too many requests.", false},
		{"per-minute delay", 429, body("Too many requests."), "30", model, "429 Too many requests.", false},
		{"unsupported quota", 400, body("Model gemini-4-argon is not supported for per-user quota requests."), "", "gemini-4-argon", "400 Model gemini-4-argon is not supported for per-user quota requests. gemini-4-argon" + unavailable, false},
		{"unsupported request", 400, body("Model gemini-4-argon isn't supported for this request."), "", "gemini-4-argon", "400 Model gemini-4-argon isn't supported for this request. gemini-4-argon" + unavailable, false},
		{"array authentication", 401, `[{"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED"}}]`, "", model, "401 Request had invalid authentication credentials. " + signIn, false},
		{"typed scope failure", 403, reason("ACCESS_TOKEN_SCOPE_INSUFFICIENT"), "", model, "403 Permission denied. " + signIn, false},
		{"flat scope failure", 403, body("Request had insufficient authentication scopes."), "", model, "403 Request had insufficient authentication scopes. " + signIn, false},
		{"disabled service", 403, reason("SERVICE_DISABLED"), "", model, "403 Permission denied. " + disabled, false},
		{"ineligible account", 403, body("Permission denied."), "", model, "403 Permission denied. " + ineligible, false},
		{"SSE error", 400, "event: error\ndata: {\"error\":{\"message\":\"Function call is missing a thought_signature.\",\"code\":\"invalid_request\"},\"event_type\":\"error\"}\n\n", "", model, "400 Function call is missing a thought_signature.", false},
		{"malformed body", 502, "  upstream unavailable\n", "", model, "502 upstream unavailable", false},
		{"malformed details", 403, `{"error":{"message":"Permission denied.","details":[null,0,{}]}}`, "", model, "403 Permission denied. " + ineligible, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			if tc.after != "" {
				h.Set("Retry-After", tc.after)
			}
			got := classifyError(tc.status, h, tc.body, tc.id)
			if got.message != tc.want || got.final != tc.final {
				t.Fatalf("got %q final=%v; want %q final=%v", got.message, got.final, tc.want, tc.final)
			}
		})
	}
}
