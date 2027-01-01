package minyan

import (
	"errors"
	"maps"
	"regexp"
	"strconv"
	"strings"
)

// reasoningKeys are the provider options that set up reasoning at one vendor or another.
var reasoningKeys = []string{"thinking", "effort", "reasoning", "reasoning_effort", "reasoningConfig", "thinkingConfig", "think"}

// configuresReasoning reports whether the app's own provider options already set up reasoning.
func configuresReasoning(options map[string]any) bool {
	google, _ := options["google"].(map[string]any)
	for _, k := range reasoningKeys {
		if options[k] != nil || google[k] != nil {
			return true
		}
	}
	return false
}

// providerOptions returns the app's own provider options with those for the thinking level added.
func providerOptions(m Model, l ThinkingLevel, o StreamOptions) map[string]any {
	out := map[string]any{}
	maps.Copy(out, o.ProviderOptions)
	if o.ThinkingOptions != nil {
		if l != "" && l != ThinkingOff {
			maps.Copy(out, o.ThinkingOptions(l))
		}
		return out
	}
	if configuresReasoning(out) {
		return out
	}
	for k, v := range defaultThinking(m, l, o.MaxOutputTokens) {
		// Google's options share one key, so keep the app's own next to the default.
		if own, ok := out[k].(map[string]any); ok {
			both := maps.Clone(own)
			maps.Copy(both, v.(map[string]any))
			v = both
		}
		out[k] = v
	}
	return out
}

// defaultThinking returns the provider options that l stands for on m, or nil when m can't reason
// or its vendor is not known here. A wrapped model is not known either. maxOutput is the app's own
// output limit, or 0.
func defaultThinking(m Model, l ThinkingLevel, maxOutput int) map[string]any {
	if l == "" || l == ThinkingOff {
		return nil
	}
	effort := string(l)
	if l == ThinkingMinimal {
		effort = string(ThinkingLow) // few models have a level below low, and the others reject it
	}
	id := strings.ToLower(m.ModelID())
	id = id[strings.LastIndex(id, "/")+1:]

	switch vendorOf(m) {
	case "anthropic": // also Claude on Azure, and AnthropicChat of bedrock and vertex
		adaptive, ok := claudeThinking(id)
		if !ok {
			return nil
		}
		if adaptive {
			// Newer models leave the text of their reasoning out unless asked for a summary.
			return map[string]any{"effort": effort, "thinking": map[string]any{"type": "adaptive", "display": "summarized"}}
		}
		budget := thinkingBudget(l)
		if maxOutput > 0 { // the budget is part of the limit and has to leave room for the reply
			budget = min(budget, maxOutput/2)
		}
		if budget < 1024 { // the least Claude accepts
			return nil
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled", "budgetTokens": budget}}
	case "bedrock":
		adaptive, ok := claudeThinking(id)
		if !ok {
			return nil
		}
		if adaptive {
			return map[string]any{"reasoningConfig": map[string]any{"type": "adaptive", "maxReasoningEffort": effort}}
		}
		return map[string]any{"reasoningConfig": map[string]any{"type": "enabled", "budgetTokens": thinkingBudget(l)}}
	case "google":
		if !geminiThinks(id) {
			return nil
		}
		config := map[string]any{"includeThoughts": true}
		if strings.HasPrefix(id, "gemini-2.5") {
			config["thinkingBudget"] = thinkingBudget(l)
		} else {
			config["thinkingLevel"] = effort
		}
		return map[string]any{"google": map[string]any{"thinkingConfig": config}}
	case "vertex":
		if !geminiThinks(id) {
			return nil
		}
		return map[string]any{"reasoning_effort": effort}
	case "ollama":
		if strings.HasPrefix(id, "gpt-oss") {
			return map[string]any{"think": effort}
		}
		return map[string]any{"think": true} // the other models have no levels
	case "openai", "azure", "xai", "openaicompat": // openaicompat serves OpenRouter, Groq and many more
		if strings.HasPrefix(id, "gpt-3") || strings.HasPrefix(id, "gpt-4") || strings.HasPrefix(id, "chatgpt") ||
			strings.HasPrefix(id, "gpt-5") && strings.Contains(id, "-chat") {
			return nil
		}
		return map[string]any{"reasoning_effort": effort}
	}
	return nil
}

var claudeVersion = regexp.MustCompile(`claude-[a-z]+-(\d+)(?:-(\d{1,2}))?(?:\D|$)`)

// claudeThinking reports whether a Claude model can reason, and whether it is told how much by
// effort (4.6 and later) rather than by a token budget.
func claudeThinking(id string) (adaptive, ok bool) {
	major, minor := claudeNumber(id)
	return major > 4 || major == 4 && minor >= 6, major >= 4
}

// claudeNumber returns the version of a Claude model, or zeros for any other.
func claudeNumber(id string) (major, minor int) {
	v := claudeVersion.FindStringSubmatch(id)
	if v == nil {
		return 0, 0
	}
	major, _ = strconv.Atoi(v[1])
	minor, _ = strconv.Atoi(v[2]) // 0 when there is none, or a date
	return major, minor
}

// dropOldThinking adds to options that Claude leaves out thinking that no longer fits, and reports
// whether it did. Claude 5.1 and later tie their thinking to the system prompt, tools and messages
// before it. Without this they can reject a conversation whose prompt or tools changed, or that was
// compacted. It is part of adaptive thinking, which these models use when nothing is set.
func dropOldThinking(m Model, options map[string]any) bool {
	major, minor := claudeNumber(strings.ToLower(m.ModelID()))
	if vendorOf(m) != "anthropic" || major < 5 || major == 5 && minor < 1 {
		return false
	}
	own, ok := options["thinking"].(map[string]any)
	if options["thinking"] != nil && !ok || own["type"] != nil && own["type"] != "adaptive" {
		return false
	}
	for _, k := range []string{"blockBinding", "block_binding"} {
		if _, set := own[k]; set {
			return false // the app decides
		}
	}
	thinking := map[string]any{"type": "adaptive"}
	maps.Copy(thinking, own)
	thinking["blockBinding"] = map[string]any{"prefixMismatchBehavior": "drop_block"}
	options["thinking"] = thinking
	return true
}

// rejectsDropping reports whether err says that the platform doesn't know what dropOldThinking adds.
func rejectsDropping(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == 400 &&
		(strings.Contains(api.Message, "block_binding") || strings.Contains(api.Message, "thinking-binding-controls"))
}

func geminiThinks(id string) bool {
	return strings.HasPrefix(id, "gemini-") && !strings.HasPrefix(id, "gemini-1") && !strings.HasPrefix(id, "gemini-2.0")
}

// thinkingBudget is the token budget for models that have no levels.
func thinkingBudget(l ThinkingLevel) int {
	switch l {
	case ThinkingMinimal, ThinkingLow:
		return 1024
	case ThinkingMedium:
		return 4096
	default:
		return 8192
	}
}

var fixedTemperature = regexp.MustCompile(`^(gpt-6|gpt-5$|gpt-5-|o[134]($|-))`)

// takesTemperature reports whether a model accepts a temperature, as far as known here. The others answer
// a request that has one with an error.
func takesTemperature(id string) bool {
	id = strings.ToLower(id)
	id = id[strings.LastIndex(id, "/")+1:]
	major, minor := claudeNumber(id)
	if major > 4 || major == 4 && minor >= 7 {
		return false
	}
	return !fixedTemperature.MatchString(id) || strings.Contains(id, "-chat")
}
