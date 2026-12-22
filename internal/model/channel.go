package model

import (
	"fmt"
	"strings"
)

// ResolveChannelModel is resolve_channel_model: the one channel->model
// mapping; a lone override of either raises.
func ResolveChannelModel(kind, modelID *string, effort string, steps, timeout int) (ChannelSpec, error) {
	if effort == "" {
		effort = "high"
	}
	if steps == 0 {
		steps = 120
	}
	if timeout == 0 {
		timeout = 3600
	}
	useDefault := kind == nil && modelID == nil
	if (kind == nil) != (modelID == nil) {
		k, m := "<nil>", "<nil>"
		if kind != nil {
			k = fmt.Sprintf("%q", *kind)
		}
		if modelID != nil {
			m = fmt.Sprintf("%q", *modelID)
		}
		return ChannelSpec{}, fmt.Errorf("channel and model must be overridden TOGETHER (a bare-id/provider-prefixed mismatch fails silently downstream); got kind=%s, model=%s", k, m)
	}
	k := ""
	if kind == nil {
		k = "opencode"
	} else {
		k = *kind
	}
	valid := false
	for _, c := range Channels {
		if c == k {
			valid = true
		}
	}
	if !valid {
		return ChannelSpec{}, fmt.Errorf("unknown channel %q; expected one of %v", k, Channels)
	}
	m := ""
	if modelID == nil {
		m = defaultModelForChannel(k)
	} else {
		m = *modelID
	}
	if strings.TrimSpace(m) == "" {
		if useDefault {
			return ChannelSpec{Kind: k, Model: "", Effort: effort, Steps: steps, Timeout: timeout}, nil
		}
		return ChannelSpec{}, fmt.Errorf("model override must not be empty")
	}
	if k == "opencode" && !strings.Contains(m, "/") {
		return ChannelSpec{}, fmt.Errorf("opencode channel needs a provider-prefixed model id in HARNESS2_IMPROVER_MODEL or HARNESS2_SOLVER_MODEL, got %q", m)
	}
	if k == "claude_cli" && strings.Contains(m, "/") {
		return ChannelSpec{}, fmt.Errorf("claude_cli channel takes a bare Anthropic id (e.g. %q), got %q", defaultModelForChannel("claude_cli"), m)
	}
	return ChannelSpec{Kind: k, Model: m, Effort: effort, Steps: steps, Timeout: timeout}, nil
}

// defaultModelForChannel is config.PROPOSER_MODEL_BY_CHANNEL, injected by the
// caller through SetChannelModels so model stays dependency-free.
var channelModels = map[string]string{}

// SetChannelModels sets the per-channel default model ids (config supplies
// them at startup).
func SetChannelModels(m map[string]string) {
	channelModels = m
}

func defaultModelForChannel(kind string) string {
	return channelModels[kind]
}
