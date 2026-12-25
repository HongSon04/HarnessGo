package plugin

// BeforeTaskPayload is the typed payload for EventBeforeTask.
type BeforeTaskPayload struct {
	Domain string   `json:"domain"`
	TaskID string   `json:"task_id"`
	K      int      `json:"k"`
	Modes  []string `json:"modes"`
}

// ToMap converts the payload to the map shape expected by HookBus.Emit.
func (p BeforeTaskPayload) ToMap() map[string]any {
	modes := make([]string, len(p.Modes))
	copy(modes, p.Modes)
	return map[string]any{
		"domain":  p.Domain,
		"task_id": p.TaskID,
		"k":       p.K,
		"modes":   modes,
	}
}

// AfterTaskPayload is the typed payload for EventAfterTask.
type AfterTaskPayload struct {
	Domain string   `json:"domain"`
	TaskID string   `json:"task_id"`
	K      int      `json:"k"`
	Modes  []string `json:"modes"`
	OK     bool     `json:"ok"`
	Status string   `json:"status"`
}

// ToMap converts the payload to the map shape expected by HookBus.Emit.
func (p AfterTaskPayload) ToMap() map[string]any {
	modes := make([]string, len(p.Modes))
	copy(modes, p.Modes)
	return map[string]any{
		"domain":  p.Domain,
		"task_id": p.TaskID,
		"k":       p.K,
		"modes":   modes,
		"ok":      p.OK,
		"status":  p.Status,
	}
}

// AfterRolloutPayload is the typed payload for EventAfterRollout.
type AfterRolloutPayload struct {
	TaskID string `json:"task_id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	RunID  string `json:"run_id"`
}

// ToMap converts the payload to the map shape expected by HookBus.Emit.
func (p AfterRolloutPayload) ToMap() map[string]any {
	return map[string]any{
		"task_id": p.TaskID,
		"label":   p.Label,
		"ok":      p.OK,
		"run_id":  p.RunID,
	}
}

// AfterSelectionPayload is the typed payload for EventAfterSelection.
type AfterSelectionPayload struct {
	TaskID      string `json:"task_id"`
	Mode        string `json:"mode"`
	K           int    `json:"k"`
	ChosenLabel string `json:"chosen_label"`
	OK          bool   `json:"ok"`
}

// ToMap converts the payload to the map shape expected by HookBus.Emit.
func (p AfterSelectionPayload) ToMap() map[string]any {
	return map[string]any{
		"task_id":      p.TaskID,
		"mode":         p.Mode,
		"k":            p.K,
		"chosen_label": p.ChosenLabel,
		"ok":           p.OK,
	}
}

// BeforeProposePayload is the typed payload for EventBeforePropose.
type BeforeProposePayload struct {
	Label   string `json:"label"`
	Channel string `json:"channel"`
}

// ToMap converts the payload to the map shape expected by HookBus.Emit.
func (p BeforeProposePayload) ToMap() map[string]any {
	return map[string]any{
		"label":   p.Label,
		"channel": p.Channel,
	}
}

// AfterProposePayload is the typed payload for EventAfterPropose.
type AfterProposePayload struct {
	Label    string  `json:"label"`
	Channel  string  `json:"channel"`
	OK       bool    `json:"ok"`
	CostUSD  float64 `json:"cost_usd"`
	Attempts int     `json:"attempts"`
}

// ToMap converts the payload to the map shape expected by HookBus.Emit.
func (p AfterProposePayload) ToMap() map[string]any {
	return map[string]any{
		"label":    p.Label,
		"channel":  p.Channel,
		"ok":       p.OK,
		"cost_usd": p.CostUSD,
		"attempts": p.Attempts,
	}
}

// ValidHookEvents returns a fresh slice containing every supported hook event name.
func ValidHookEvents() []string {
	return []string{
		EventBeforeTask,
		EventAfterTask,
		EventAfterRollout,
		EventAfterSelection,
		EventBeforePropose,
		EventAfterPropose,
	}
}

// IsValidHookEvent reports whether ev is one of the harness's supported hook events.
func IsValidHookEvent(ev string) bool {
	switch ev {
	case EventBeforeTask,
		EventAfterTask,
		EventAfterRollout,
		EventAfterSelection,
		EventBeforePropose,
		EventAfterPropose:
		return true
	default:
		return false
	}
}
