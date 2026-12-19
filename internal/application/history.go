package application

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/persistence"
)

type ListLogsOptions struct {
	StartDir       string
	ConfigDir      string
	Operation      string
	Limit          int
	ViolationsOnly bool
}

// ListLogs reads the current Service's local history without requiring it to be running.
func ListLogs(ctx context.Context, options ListLogsOptions) ([]persistence.Entry, error) {
	cfg, err := config.LoadService(options.StartDir, options.ConfigDir)
	if err != nil {
		return nil, err
	}
	if options.Limit < 0 {
		return nil, errors.New("history limit must be positive")
	}
	var c *contract.Contract
	if options.Operation != "" || cfg.History.RedactSensitive {
		// A missing or invalid Contract still allows a conservatively masked read.
		c, _ = (libopenapi.Loader{}).Load(cfg.Contract)
	}
	filter := persistence.ListOptions{
		Operation: options.Operation, Limit: options.Limit, ViolationsOnly: options.ViolationsOnly,
	}
	if c != nil && filter.Operation != "" {
		if operation, ok := c.ResolveOperation(filter.Operation); ok {
			filter.Operation = operation.Anchor()
		}
	}
	entries, err := persistence.List(ctx, historyPath(cfg.Directory), filter)
	if err != nil {
		return nil, errors.New("could not read local history")
	}
	for i := range entries {
		if cfg.History.RedactSensitive {
			entries[i].MaskCredentials(c)
		}
		if !cfg.History.CaptureBodies {
			entries[i].RequestBody, entries[i].ResponseBody = nil, nil
		}
	}
	return entries, nil
}

func historyPath(directory string) string {
	return filepath.Join(directory, ".local", "history.db")
}
