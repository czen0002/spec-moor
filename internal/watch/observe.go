package watch

import (
	"os"

	"github.com/czen/specmoor/internal/inputs"
)

type observation struct {
	info    os.FileInfo
	failure string
}

func observe(path inputs.Path) observation {
	info, err := statInput(path)
	if err != nil {
		return observation{failure: err.Error()}
	}
	return observation{info: info}
}

func statInput(path inputs.Path) (os.FileInfo, error) {
	if path.Boundary == "" {
		return os.Stat(path.Name)
	}
	root, err := inputs.OpenFixtureRoot(path.Boundary)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Stat(path.Name)
}

func (o observation) same(other observation) bool {
	if o.info == nil || other.info == nil {
		return o.info == nil && other.info == nil && o.failure == other.failure
	}
	return os.SameFile(o.info, other.info) && o.info.Mode() == other.info.Mode() &&
		(o.info.IsDir() || (o.info.Size() == other.info.Size() && o.info.ModTime().Equal(other.info.ModTime())))
}
