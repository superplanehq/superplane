package workspaces

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type workspaceFileSnapshot struct {
	info   os.FileInfo
	digest [sha256.Size]byte
}

func (s workspaceFileSnapshot) matches(other workspaceFileSnapshot) bool {
	if s.info == nil || other.info == nil {
		return s.info == nil && other.info == nil
	}
	return sameWorkspaceFile(s.info, other.info) && s.digest == other.digest
}

func sameWorkspaceFile(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Mode() == after.Mode() &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func snapshotWorkspaceFile(directory *os.Root, name string) (workspaceFileSnapshot, error) {
	var snapshot workspaceFileSnapshot
	info, err := directory.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return snapshot, nil
	}
	if err != nil {
		return snapshot, err
	}
	if !info.Mode().IsRegular() {
		return snapshot, errors.New("the destination must be a regular file without symbolic links")
	}
	// A file can become a symlink or FIFO after Lstat. Do not follow it or block.
	file, err := directory.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return snapshot, err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil {
		return snapshot, err
	}
	if !sameWorkspaceFile(info, actual) {
		return snapshot, errors.New("the file changed while opening")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return snapshot, err
	}
	after, err := directory.Lstat(name)
	if err != nil {
		return snapshot, err
	}
	if !sameWorkspaceFile(info, after) {
		return snapshot, errors.New("the file changed while reading")
	}
	return workspaceFileSnapshot{info: after, digest: [sha256.Size]byte(hash.Sum(nil))}, nil
}

func snapshotWorkspaceSetupDestinations(files []openapi_client.FactoriesFactoryConfigurationFile) (map[string]workspaceFileSnapshot, error) {
	directory, err := openConfigurationInputDirectory(".")
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	originals := make(map[string]workspaceFileSnapshot)
	for _, file := range files {
		filename := file.GetPath()
		snapshot, err := inspectWorkspaceSetupDestination(directory, filename)
		if err != nil {
			return nil, fmt.Errorf("check template destination %s: %w", terminalText(filename), err)
		}
		if snapshot.info != nil {
			originals[filename] = snapshot
		}
	}
	return originals, nil
}

func inspectWorkspaceSetupDestination(directory *os.Root, filename string) (workspaceFileSnapshot, error) {
	parent, err := openWorkspaceSetupParent(directory, path.Dir(filename), false)
	if errors.Is(err, os.ErrNotExist) {
		return workspaceFileSnapshot{}, nil
	}
	if err != nil {
		return workspaceFileSnapshot{}, err
	}
	defer parent.Close()
	return snapshotWorkspaceFile(parent, path.Base(filename))
}

func checkWorkspaceSetupDestinations(directory *os.Root, preview workspaceSetupPreview) error {
	for _, file := range preview.files {
		filename := file.GetPath()
		snapshot, err := inspectWorkspaceSetupDestination(directory, filename)
		if err != nil {
			return fmt.Errorf("check template destination %s: %w", terminalText(filename), err)
		}
		if preview.originals == nil && snapshot.info != nil {
			return fmt.Errorf("check template destination %s: %w", terminalText(filename), os.ErrExist)
		}
		if !preview.originals[filename].matches(snapshot) {
			return workspaceSetupDestinationChanged(filename)
		}
	}
	return nil
}

func workspaceSetupDestinationChanged(filename string) error {
	return fmt.Errorf("%s changed since review. Run superplane workspace init again to review the files", terminalText(filename))
}

func openWorkspaceSetupParent(directory *os.Root, name string, create bool) (*os.Root, error) {
	parent, err := directory.OpenRoot(".")
	if err != nil || name == "." {
		return parent, err
	}
	for _, part := range strings.Split(name, "/") {
		next, err := openWorkspaceSetupSubdirectory(parent, part, create)
		parent.Close()
		if err != nil {
			return nil, err
		}
		parent = next
	}
	return parent, nil
}

func openWorkspaceSetupSubdirectory(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, fmt.Errorf("unsafe template directory %s: use a directory without symbolic links", terminalText(name))
	}
	directory, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := directory.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		directory.Close()
		return nil, fmt.Errorf("template directory %s changed while opening", terminalText(name))
	}
	return directory, nil
}

type workspaceSetupFile struct {
	path      string
	parent    *os.Root
	private   string
	original  workspaceFileSnapshot
	template  workspaceFileSnapshot
	captured  bool
	published bool
}

func installWorkspaceSetupFiles(directory *os.Root, preview workspaceSetupPreview) (err error) {
	if err := checkWorkspaceSetupDestinations(directory, preview); err != nil {
		return err
	}
	files := make([]*workspaceSetupFile, 0, len(preview.files))
	defer func() {
		err = finishWorkspaceSetupFiles(files, err)
	}()
	for _, file := range preview.files {
		filename := file.GetPath()
		staged, err := stageWorkspaceSetupFile(directory, file, preview.originals[filename])
		if staged != nil {
			files = append(files, staged)
		}
		if err != nil {
			return fmt.Errorf("stage %s: %w", terminalText(filename), err)
		}
	}
	for _, file := range files {
		if err := file.captureOriginal(directory); err != nil {
			return err
		}
	}
	return publishWorkspaceSetupFiles(directory, files)
}

func stageWorkspaceSetupFile(directory *os.Root, file openapi_client.FactoriesFactoryConfigurationFile, original workspaceFileSnapshot) (*workspaceSetupFile, error) {
	filename := file.GetPath()
	parent, err := openWorkspaceSetupParent(directory, path.Dir(filename), true)
	if err != nil {
		return nil, err
	}
	private := ".superplane-init-" + rand.Text()
	if err := parent.Mkdir(private, 0700); err != nil {
		parent.Close()
		return nil, err
	}
	staged := &workspaceSetupFile{path: filename, parent: parent, private: private, original: original}
	temporary := path.Join(private, "template")
	err = stageConfigurationFile(stagedConfigurationFile{directory: parent, temporary: temporary}, file.GetContent())
	if err == nil {
		staged.template, err = snapshotWorkspaceFile(parent, temporary)
	}
	return staged, err
}

func (f *workspaceSetupFile) checkParent(directory *os.Root) error {
	current, err := openWorkspaceSetupParent(directory, path.Dir(f.path), false)
	if err != nil {
		return err
	}
	defer current.Close()
	actual, err := current.Stat(".")
	if err != nil {
		return err
	}
	expected, err := f.parent.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(expected, actual) {
		return workspaceSetupDestinationChanged(f.path)
	}
	return nil
}

func (f *workspaceSetupFile) captureOriginal(directory *os.Root) error {
	if f.original.info == nil {
		return nil
	}
	if err := f.checkParent(directory); err != nil {
		return err
	}
	if err := f.parent.Rename(path.Base(f.path), path.Join(f.private, "original")); err != nil {
		return fmt.Errorf("back up %s: %w", terminalText(f.path), err)
	}
	f.captured = true
	return f.verifyOriginal()
}

func (f *workspaceSetupFile) verifyOriginal() error {
	if !f.captured {
		return nil
	}
	captured, err := snapshotWorkspaceFile(f.parent, path.Join(f.private, "original"))
	if err != nil || !f.original.matches(captured) {
		return workspaceSetupDestinationChanged(f.path)
	}
	return nil
}

func publishWorkspaceSetupFiles(directory *os.Root, files []*workspaceSetupFile) error {
	for _, file := range files {
		if err := file.checkParent(directory); err != nil {
			return err
		}
		if err := file.parent.Link(path.Join(file.private, "template"), path.Base(file.path)); err != nil {
			return fmt.Errorf("publish %s: %w", terminalText(file.path), err)
		}
		file.published = true
	}
	for _, file := range files {
		if err := file.checkParent(directory); err != nil {
			return err
		}
		if err := file.verifyOriginal(); err != nil {
			return err
		}
	}
	return nil
}

func finishWorkspaceSetupFiles(files []*workspaceSetupFile, err error) error {
	rollback := err != nil
	for i := len(files) - 1; i >= 0; i-- {
		file := files[i]
		if rollback {
			file.rollback()
		} else if file.captured {
			_ = file.parent.Remove(path.Join(file.private, "original"))
		}
		_ = file.parent.Remove(path.Join(file.private, "template"))
		if removeErr := file.parent.Remove(file.private); removeErr != nil {
			backup := path.Join(path.Dir(file.path), file.private)
			err = errors.Join(err, fmt.Errorf("check %s for recoverable copies of %s before removing the directory: %w", terminalText(backup), terminalText(file.path), removeErr))
		}
		file.parent.Close()
	}
	return err
}

func (f *workspaceSetupFile) rollback() {
	name := path.Base(f.path)
	if f.published {
		f.withdrawTemplate(name)
	}
	if f.captured {
		original := path.Join(f.private, "original")
		// Link can restore a regular file or symlink without replacing another edit.
		if err := f.parent.Link(original, name); err == nil {
			_ = f.parent.Remove(original)
		}
	}
}

func (f *workspaceSetupFile) withdrawTemplate(name string) {
	current, err := snapshotWorkspaceFile(f.parent, name)
	if err != nil || !f.template.matches(current) {
		return
	}
	// Move the entry before checking it again. A concurrent replacement must
	// survive even if it arrived after the check above.
	withdrawn := path.Join(f.private, "withdrawn")
	if err := f.parent.Rename(name, withdrawn); err != nil {
		return
	}
	current, err = snapshotWorkspaceFile(f.parent, withdrawn)
	if (err == nil && f.template.matches(current)) || f.parent.Link(withdrawn, name) == nil {
		_ = f.parent.Remove(withdrawn)
	}
}
