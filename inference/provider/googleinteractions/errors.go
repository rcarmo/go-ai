// Package googleinteractions implements the Google Interactions wire protocol.
package googleinteractions

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

type classifiedError struct {
	message string
	// final suppresses request-level retry, even for an HTTP 429.
	final bool
}

var (
	allowanceMessage = regexp.MustCompile(`(?i)reached (?:your monthly|today's) .*?(?:allowance|limit)`)
	monthlyQuotaID   = regexp.MustCompile(`Month|Per30Days|Week|PerDay`)
	dailyLimit       = regexp.MustCompile(`(?i)rate limit exceeded(?: for model \S+)? \((?:limit: (\d+) )?(?:tokens|requests|usage|allowance) per (?:month|day)\)`)
	unsupportedModel = regexp.MustCompile(`(?i)not supported for per-user quota|(?:isn't|aren't) supported for this request`)
)

func classifyError(status int, headers http.Header, body, model string) classifiedError {
	provider := parseErrorBody(body)
	message := strconv.Itoa(status)
	if provider.message != "" {
		message += " " + provider.message
	}
	const signIn = "Run /login to sign in again."
	const guide = "Learn more: https://ai.dev/connect"
	notOnPlan := model + " is not available on the Google AI Ultra plan. Choose another model."
	switch status {
	case http.StatusTooManyRequests:
		wait, hasWait := finiteNumber(headers.Get("Retry-After"))
		hasWait = hasWait && wait >= 0
		explained := allowanceMessage.MatchString(provider.message)
		sanitised := dailyLimit.FindStringSubmatch(provider.message)
		upgradeOnly := !hasWait && strings.Contains(provider.message, "Please upgrade your tier") && !strings.Contains(provider.message, "Please retry in")
		if (sanitised != nil && sanitised[1] == "0") || (!explained && (provider.zeroLimit || upgradeOnly)) {
			return classifiedError{message + " " + notOnPlan, true}
		}
		hasReset := hasWait && wait >= 300
		if explained || sanitised != nil || provider.allowance || hasReset {
			if explained {
				if hasReset {
					message += " Resets in " + formatReset(wait) + "."
				}
				return classifiedError{message + " " + guide, true}
			}
			message += " Monthly Google AI Ultra allowance reached"
			if hasReset {
				message += " (resets in " + formatReset(wait) + ")"
			}
			return classifiedError{message + ". Use a Gemini API key until then. " + guide, true}
		}
	case http.StatusBadRequest:
		if unsupportedModel.MatchString(provider.message) {
			message += " " + notOnPlan
		}
	case http.StatusUnauthorized:
		message += " " + signIn
	case http.StatusForbidden, http.StatusPaymentRequired:
		lower := strings.ToLower(provider.message)
		switch {
		case status == http.StatusForbidden && (provider.reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" || strings.Contains(lower, "insufficient authentication scopes")):
			message += " " + signIn
		case status == http.StatusForbidden && (provider.reason == "SERVICE_DISABLED" || strings.Contains(lower, "oauth client is not authorized")):
			message += " The Google AI Ultra plan is currently unavailable in Pi."
		default:
			message += " Your Google account does not have an eligible Google AI Ultra plan. Upgrade at https://ai.dev/ultra, or use a Gemini API key."
		}
	}
	return classifiedError{message: message}
}

func finiteNumber(value string) (float64, bool) {
	n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

func formatReset(seconds float64) string {
	minutes := math.Ceil(seconds / 60)
	days, hours := math.Floor(minutes/1440), math.Floor(math.Mod(minutes, 1440)/60)
	switch {
	case days > 0:
		return fmt.Sprintf("%.0fd %.0fh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%.0fh %.0fm", hours, math.Mod(minutes, 60))
	default:
		return fmt.Sprintf("%.0fm", minutes)
	}
}

type errorBody struct {
	message, reason      string
	allowance, zeroLimit bool
}

// Google's HTTP errors can be wrapped in an object, an array, or an SSE event.
func parseErrorBody(body string) errorBody {
	body = strings.TrimSpace(body)
	data := body
	if !strings.HasPrefix(data, "{") && !strings.HasPrefix(data, "[") {
		data = ""
		for line := range strings.SplitSeq(body, "\n") {
			if payload, ok := strings.CutPrefix(line, "data:"); ok {
				data = strings.TrimSpace(payload)
				break
			}
		}
	}
	raw := json.RawMessage(data)
	if strings.HasPrefix(data, "[") {
		var entries []json.RawMessage
		if json.Unmarshal(raw, &entries) != nil || len(entries) == 0 {
			return errorBody{message: body}
		}
		raw = entries[0]
	}
	var envelope struct {
		Error struct {
			Message *string         `json:"message"`
			Details json.RawMessage `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Error.Message == nil {
		return errorBody{message: body}
	}
	out := errorBody{message: *envelope.Error.Message}
	var details []json.RawMessage
	if json.Unmarshal(envelope.Error.Details, &details) != nil {
		return out
	}
	var reasonSeen, quotaSeen bool
	for _, raw := range details {
		var detail struct {
			Type       string          `json:"@type"`
			Reason     string          `json:"reason"`
			Violations json.RawMessage `json:"violations"`
		}
		if json.Unmarshal(raw, &detail) != nil {
			continue
		}
		switch {
		case !reasonSeen && strings.HasSuffix(detail.Type, "google.rpc.ErrorInfo"):
			out.reason, reasonSeen = detail.Reason, true
		case !quotaSeen && strings.HasSuffix(detail.Type, "google.rpc.QuotaFailure"):
			out.allowance, out.zeroLimit = quotaViolation(detail.Violations)
			quotaSeen = true
		}
	}
	return out
}

func quotaViolation(raw json.RawMessage) (allowance, zeroLimit bool) {
	var violations []struct {
		ID    string          `json:"quotaId"`
		Value json.RawMessage `json:"quotaValue"`
	}
	if json.Unmarshal(raw, &violations) != nil || len(violations) == 0 {
		return false, false
	}
	chosen := violations[0]
	for _, v := range violations {
		if monthlyQuotaID.MatchString(v.ID) {
			chosen, allowance = v, true
			break
		}
	}
	// Google serialises int64 quota values as strings, but also accept a JSON number.
	var text string
	if json.Unmarshal(chosen.Value, &text) != nil {
		text = string(chosen.Value)
	}
	number, ok := finiteNumber(text)
	return allowance, ok && number == 0
}
