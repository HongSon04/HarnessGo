package schedule

import "github.com/HongSon04/HarnessGo/v2/internal/model"

// dead is _dead: a RunView for a rollout that never produced a run directory.
func dead(label, rid, deadDir, errText string) model.RunView {
	return model.RunView{Label: label, RunID: rid, RunDir: deadDir, OK: false, Delivered: false, Error: errText}
}
