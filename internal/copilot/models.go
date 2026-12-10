package copilot

import (
	"context"
	"slices"
	"time"

	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/runner"
)

// NewProber discovers Copilot's model catalog through the CLI.
func NewProber(bin string, run runner.OS, configured []string) *Prober {
	return &Prober{bin: bin, run: run, configured: configured}
}

type Prober struct {
	bin        string
	run        runner.OS
	configured []string
}

func (*Prober) Tool() mission.Tool { return mission.ToolCopilot }

func (p *Prober) Probe(ctx context.Context) (mission.ModelSet, error) {
	models, err := listModels(ctx, p.run, p.bin)
	return modelSet(models, p.configured, err), nil
}

func modelSet(models []modelDescriptor, configured []string, probeErr error) mission.ModelSet {
	set := mission.ModelSet{Default: "auto"}
	set.Options = append(set.Options, mission.ModelOption{Value: "auto", Label: "Auto", Detail: "Copilot chooses the model"})
	if probeErr != nil {
		set.Err = probeErr.Error()
	} else {
		set.ProbedAt = time.Now()
	}

	for _, model := range models {
		_, exists := set.Option(model.ID)
		if model.ID == "" || exists || mission.ValidateModelFlag("model", model.ID) != nil {
			continue
		}
		option := mission.ModelOption{Value: model.ID, Label: model.Name, Detail: model.Description}
		if option.Label == "" {
			option.Label = model.ID
		}
		for _, effort := range model.Efforts {
			if effort != "" && mission.ValidateModelFlag("effort", effort) == nil && !slices.Contains(option.Efforts, effort) {
				option.Efforts = append(option.Efforts, effort)
			}
		}
		set.Options = append(set.Options, option)
	}

	for _, id := range configured {
		_, exists := set.Option(id)
		if id != "" && !exists && mission.ValidateModelFlag("model", id) == nil {
			set.Options = append(set.Options, mission.ModelOption{Value: id, Label: id, Detail: "from your q configuration"})
		}
	}
	return set
}
