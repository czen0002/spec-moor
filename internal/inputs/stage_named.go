//go:build !linux

package inputs

func (f *stagedFile) stage() error {
	return f.stageNamed()
}
