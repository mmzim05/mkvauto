package detach

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// Registry is the folder where the running jobs of every kind are
// recorded, one file per job. After a restart the new session lists the
// jobs of each kind and follows them.
type Registry struct{ dir string }

// NewRegistry is the registry kept in dir.
func NewRegistry(dir string) *Registry { return &Registry{dir: dir} }

// safeName is what a kind or a ref may contain: they become a file name.
var safeName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (r *Registry) path(kind, ref string) (string, error) {
	if !safeName.MatchString(kind) || !safeName.MatchString(ref) {
		return "", fmt.Errorf("job %q %q: names may hold letters, digits, . _ -", kind, ref)
	}
	return filepath.Join(r.dir, kind+"-"+ref+".json"), nil
}

// Save records the job under its Kind and Ref.
func (r *Registry) Save(job *Job) error {
	path, err := r.path(job.Kind, job.Ref)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return fmt.Errorf("make the jobs folder: %w", err)
	}
	return job.Write(path)
}

// Load reads the recorded job; an error satisfying os.ErrNotExist means
// there is none.
func (r *Registry) Load(kind, ref string) (*Job, error) {
	path, err := r.path(kind, ref)
	if err != nil {
		return nil, err
	}
	return Read(path)
}

// List reads every recorded job of the kind; records that cannot be read
// are skipped.
func (r *Registry) List(kind string) ([]*Job, error) {
	files, err := filepath.Glob(filepath.Join(r.dir, kind+"-*.json"))
	if err != nil {
		return nil, err
	}
	var jobs []*Job
	for _, file := range files {
		if job, err := Read(file); err == nil && job.Kind == kind {
			jobs = append(jobs, job)
		}
	}
	return jobs, nil
}

// Remove forgets the job; one that is not recorded is not an error.
func (r *Registry) Remove(kind, ref string) error {
	path, err := r.path(kind, ref)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Import records a job an earlier version saved at oldPath (the same
// fields, without a kind) under kind and ref, and removes the old file.
// There being no old file is not an error.
func (r *Registry) Import(oldPath, kind, ref string) error {
	job, err := Read(oldPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("import %s: %w", oldPath, err)
	}
	job.Kind, job.Ref = kind, ref
	if err := r.Save(job); err != nil {
		return err
	}
	return os.Remove(oldPath)
}
