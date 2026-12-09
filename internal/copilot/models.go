package copilot

import (
	"context"
	"time"

	"github.com/justinrush/q/internal/mission"
)

// Models supplements Copilot's automatic routing with model IDs from q's config.
// The CLI exposes its account-specific picker inside an interactive session.
type Models []string

func (Models) Tool() mission.Tool { return mission.ToolCopilot }

func (models Models) Probe(context.Context) (mission.ModelSet, error) {
	set := mission.ModelSet{Default: "auto", ProbedAt: time.Now()}
	set.Options = append(set.Options, mission.ModelOption{Value: "auto", Label: "Auto", Detail: "Copilot chooses the model"})
	for _, id := range models {
		_, exists := set.Option(id)
		if id != "" && !exists && mission.ValidateModelFlag("model", id) == nil {
			set.Options = append(set.Options, mission.ModelOption{Value: id, Label: id, Detail: "from your q configuration"})
		}
	}
	return set, nil
}
