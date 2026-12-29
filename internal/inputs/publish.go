package inputs

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// NewFile is one complete file relative to the Service configuration directory.
type NewFile struct {
	Directory, Name string
	Data            []byte
}

// Publish creates one Fixture or Rule, or a Fixture followed by a Rule.
// Each file appears complete and exclusively. A pair is not a transaction:
// a failure preserves and reports any residual names for inspection.
func Publish(serviceDir string, files []NewFile) error {
	return publish(serviceDir, files, nil)
}

func publish(serviceDir string, files []NewFile, beforePublish func(int) error) (err error) {
	selected, err := OpenServiceDirectory(serviceDir)
	if err != nil {
		return errors.New("cannot verify Service directory")
	}
	defer selected.Close()
	return selected.publish(files, beforePublish, nil)
}

// ServiceDirectory pins the selected Service for the lifetime of a creation
// command. Keep both spellings because cleaning "link/.." can change its target.
type ServiceDirectory struct {
	root     *os.Root
	selector string
}

func OpenServiceDirectory(selector string) (*ServiceDirectory, error) {
	root, err := openDirectory(filepath.Clean(selector), os.Lstat, os.OpenRoot)
	if err != nil {
		return nil, err
	}
	dir := &ServiceDirectory{root: root, selector: selector}
	if !dir.Current() {
		dir.Close()
		return nil, errors.New("Service directory changed")
	}
	return dir, nil
}

func (d *ServiceDirectory) Close() error { return d.root.Close() }
func (d *ServiceDirectory) Path() string { return filepath.Clean(d.selector) }

func (d *ServiceDirectory) Current() bool {
	original, err := os.Lstat(d.selector)
	if err != nil || !sameDirectory(d.root, original) {
		return false
	}
	clean, err := os.Lstat(d.Path())
	return err == nil && sameDirectory(d.root, clean)
}

// ReadConfig reads service.yaml through the pinned directory, even if another
// directory temporarily occupies the selected pathname.
func (d *ServiceDirectory) ReadConfig() ([]byte, error) {
	info, err := d.root.Stat("service.yaml")
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("service.yaml must be a regular file")
	}
	return d.root.ReadFile("service.yaml")
}

func (d *ServiceDirectory) HasConfig() error {
	_, err := d.root.Stat("service.yaml")
	return err
}

// Publish returns Service-relative paths of private copies retained on success.
func (d *ServiceDirectory) Publish(files []NewFile) ([]string, error) {
	var retained []string
	err := d.publish(files, nil, func(path string) { retained = append(retained, path) })
	return retained, err
}

func (d *ServiceDirectory) publish(files []NewFile, beforePublish func(int) error, retain func(string)) (err error) {
	if !d.Current() {
		return errors.New("Service directory changed")
	}
	service := d.root
	pair := len(files) == 2 && files[0].Directory == "fixtures" && files[1].Directory == "rules"
	if len(files) != 1 && !pair {
		return errors.New("expected one Service file or a Fixture followed by a Rule")
	}
	for _, f := range files {
		if (f.Directory != "fixtures" && f.Directory != "rules") || !filepath.IsLocal(f.Name) ||
			strings.HasSuffix(f.Name, ".") || strings.TrimSpace(f.Name) != f.Name ||
			strings.ContainsAny(f.Name, "/\\:") || strings.ContainsFunc(f.Name, unicode.IsControl) {
			return errors.New("invalid Service file destination")
		}
	}

	// Preflight the entire set before creating even a temporary file.
	staged := make([]stagedFile, len(files))
	for i, f := range files {
		root, err := openDirectory(f.Directory, service.Lstat, service.OpenRoot)
		if err != nil {
			return fmt.Errorf("cannot verify Service directory %q", f.Directory)
		}
		defer root.Close()
		if _, err := root.Lstat(f.Name); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("destination %q already exists or is inaccessible", f.Directory+"/"+f.Name)
		}
		staged[i] = stagedFile{NewFile: f, root: root}
	}
	local, err := openStageDirectory(service, staged)
	if err != nil {
		return err
	}
	if local != nil {
		defer local.Close()
	}
	defer func() {
		var cleanupErr error
		for i := range staged {
			f := &staged[i]
			cleanupErr = errors.Join(cleanupErr, f.cleanup(service, err == nil, retain))
		}
		if cleanupErr != nil && err == nil {
			// Publication succeeded. Make every final name explicit so a
			// caller can distinguish this from a failed promotion.
			for _, f := range staged {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("published %q", f.path()))
			}
		}
		err = errors.Join(err, cleanupErr)
	}()
	for i := range staged {
		f := &staged[i]
		f.local = local
		if !f.confined(service) {
			return fmt.Errorf("directory changed for %q", f.path())
		}
		if err := f.stage(); err != nil {
			return err
		}
	}

	return promoteFiles(service, staged, beforePublish)
}

func promoteFiles(service *os.Root, staged []stagedFile, beforePublish func(int) error) (err error) {
	published := 0
	defer func() {
		if err != nil {
			for i := published - 1; i >= 0; i-- {
				err = errors.Join(err, staged[i].rollback(service))
			}
		}
	}()
	for i := range staged {
		if beforePublish != nil {
			if err := beforePublish(i); err != nil {
				return err
			}
		}
		for j := range staged {
			f := &staged[j]
			if !f.confined(service) || (j < i && !f.unchanged(service, f.Name)) {
				return fmt.Errorf("publication input changed for %q", f.path())
			}
		}
		f := &staged[i]
		// The native operation must never replace a racing destination.
		if err := f.promote(service); err != nil {
			return fmt.Errorf("publish %q: %w", f.path(), err)
		}
		published++
		if !f.unchanged(service, f.Name) {
			return fmt.Errorf("destination changed for %q", f.path())
		}
	}
	return nil
}

func openDirectory(name string, lstat func(string) (os.FileInfo, error), open func(string) (*os.Root, error)) (*os.Root, error) {
	expected, err := lstat(name)
	if err != nil {
		return nil, err
	}
	if !expected.IsDir() {
		return nil, errors.New("expected a real directory")
	}
	root, err := open(name + directoryOpenSuffix)
	if err != nil {
		return nil, err
	}
	// A link to the very directory we checked would pass SameFile alone.
	current, err := lstat(name)
	if err != nil || !current.IsDir() || !os.SameFile(current, expected) || !sameDirectory(root, expected) {
		root.Close()
		return nil, errors.New("directory changed while opening")
	}
	return root, nil
}

func sameDirectory(root *os.Root, expected os.FileInfo) bool {
	got, err := root.Stat(".")
	return err == nil && expected.IsDir() && os.SameFile(expected, got)
}

type stagedFile struct {
	NewFile
	root          *os.Root
	local         *os.Root // macOS private copies, separate from the destination
	clone         *os.File // APFS creates a new inode
	cloneIdentity os.FileInfo
	temp          string
	identity      os.FileInfo
	pin           *os.File
	digest        [sha256.Size]byte
}

func (f *stagedFile) path() string { return f.Directory + "/" + f.Name }

func (f *stagedFile) confined(service *os.Root) bool {
	// Strip the traversal suffix before checking for a substituted symlink.
	parent, err := os.Lstat(filepath.Clean(service.Name()))
	if err != nil || !sameDirectory(service, parent) {
		return false
	}
	if f.local != nil {
		local, err := service.Lstat(".local")
		if err != nil || !sameDirectory(f.local, local) {
			return false
		}
	}
	dir, err := service.Lstat(f.Directory)
	return err == nil && sameDirectory(f.root, dir)
}

func (f *stagedFile) stageError(err error) error {
	if err == nil {
		return nil
	}
	if pathErr, ok := err.(*os.PathError); ok {
		return fmt.Errorf("%s %q: %w", pathErr.Op, f.path(), pathErr.Err)
	}
	return fmt.Errorf("stage %q: %w", f.path(), err)
}

func (f *stagedFile) stageRoot() *os.Root {
	if f.local != nil {
		return f.local
	}
	return f.root
}

func (f *stagedFile) stageNamed() (err error) {
	name := ".#specmoor-" + f.Directory + "-" + rand.Text() + ".tmp"
	writer, err := f.stageRoot().OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return f.stageError(err)
	}
	defer func() { err = errors.Join(f.stageError(err), f.stageError(writer.Close())) }()
	f.temp = name
	f.identity, err = writer.Stat()
	if err != nil {
		return err
	}
	f.digest = sha256.Sum256(f.Data)
	if _, err := writer.Write(f.Data); err != nil {
		return err
	}
	// Pin the inode before closing the writer, even if both names later
	// disappear. A saved FileInfo alone cannot detect inode reuse.
	if !f.owns(name) {
		return errors.New("temporary file changed")
	}
	return f.pinIdentity()
}

func (f *stagedFile) pinIdentity() error {
	var err error
	f.pin, err = f.stageRoot().OpenFile(f.temp, stageReadFlags, 0)
	if err != nil {
		return err
	}
	info, err := f.pin.Stat()
	if err != nil || !os.SameFile(info, f.identity) || !f.owns(f.temp) {
		return errors.New("temporary file changed while opening")
	}
	return nil
}

func (f *stagedFile) owns(name string) bool {
	root, identity := f.root, f.identity
	if name == f.temp {
		root = f.stageRoot()
	} else if f.clone != nil {
		identity = f.cloneIdentity
	}
	info, err := root.Lstat(name)
	return err == nil && info.Mode().IsRegular() && os.SameFile(identity, info)
}

func (f *stagedFile) unchanged(service *os.Root, name string) bool {
	pin := f.pin
	if name == f.Name && f.clone != nil {
		pin = f.clone
	}
	info, err := pin.Stat()
	size := int64(len(f.Data))
	if err != nil || info.Size() != size {
		return false
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.NewSectionReader(pin, 0, size+1))
	return err == nil && n == size && [sha256.Size]byte(hash.Sum(nil)) == f.digest &&
		f.confined(service) && (name == "" || f.owns(name))
}

func (f *stagedFile) promote(service *os.Root) error {
	return f.promoteVia(service, publishExclusive)
}

func (f *stagedFile) promoteVia(service *os.Root, promote func(*os.File, *stagedFile) error) error {
	// Open the destination directory via the pinned child.
	dir, err := f.root.Open(".")
	if err != nil {
		return errors.New("cannot open publication directory")
	}
	defer dir.Close()
	// Validate the source immediately before native publication. Verify
	// the final identity and bytes again in promoteFiles.
	if !f.unchanged(service, f.temp) {
		return errors.New("staged file changed")
	}
	return promote(dir, f)
}

func (f *stagedFile) rollback(service *os.Root) error {
	if f.confined(service) {
		if _, err := f.root.Lstat(f.Name); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return f.residual(f.Name, func(name string) bool { return f.unchanged(service, name) })
	}
	return fmt.Errorf("could not safely remove %q", f.path())
}

func (f *stagedFile) closePins() {
	if f.clone != nil {
		f.clone.Close()
	}
	if f.pin != nil {
		f.pin.Close()
	}
}

func (f *stagedFile) cleanup(service *os.Root, success bool, retain func(string)) error {
	defer f.closePins()
	if f.temp == "" {
		return nil
	}
	if f.local != nil && success && f.unchanged(service, f.temp) {
		if retain != nil {
			retain(".local/" + f.temp)
		}
		return nil
	}
	if _, err := f.stageRoot().Lstat(f.temp); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return f.residual(f.temp, f.owns)
}

func (f *stagedFile) residual(name string, verify func(string) bool) error {
	// Evidence can help diagnose a failure, but even a pinned inode cannot
	// make a subsequent unlink conditional. Never remove either pathname.
	path := f.Directory + "/" + name
	if f.local != nil && name == f.temp {
		path = ".local/" + name
	}
	if f.identity != nil && verify(name) {
		return fmt.Errorf("preserved %q for inspection", path)
	}
	return fmt.Errorf("could not verify ownership of %q", path)
}
