package server

import (
	"context"
	"fmt"

	"github.com/erlidev/eika/internal/skill"
	"github.com/erlidev/eika/internal/skill/volume"
)

// The private skills installer computer. It mounts the skills volume and is
// how Core stages, swaps, removes and hashes skill directories without
// writing the volume itself. Like the memory computer it is not a row in
// computers, so the computers API, the UI, the idle stopper and every tool's
// computer argument never see it, and no agent run is given its executor. Its
// id is generated once per install and recorded in skills_computer, so its
// container and volume (eika-cx-<id>) belong to this install alone. It sits
// on the internal sandbox network with egress none.
const skillsRole = "skills"

// skillsMountPath is where an agent computer sees the skills volume, read-only.
const skillsMountPath = "/skills"

// recoverSkills ensures the installer computer and reconciles the skill rows
// with the volume, then publishes the installer. Rows whose directory is
// missing or changed are marked broken; unknown directories are logged and
// left alone.
func (s *Server) recoverSkills(ctx context.Context) error {
	if err := s.skills.ensure(ctx); err != nil {
		return err
	}
	in := skill.NewInstaller(skillsFiles{s.skills}, s.deps.Store)
	s.screenSkills(in)
	rep, err := in.Reconcile(ctx)
	if err != nil {
		return fmt.Errorf("reconcile skills: %w", err)
	}
	s.log.Info("skills reconciled", "broken", rep.Broken, "repaired", rep.Repaired, "unknown_directories", rep.Unknown)
	s.skills.installer.Store(in)
	return nil
}

// skillsFiles runs each volume operation through a fresh view of the
// installer computer, which each operation holds a lease on, starting it if
// the idle sweep stopped it.
type skillsFiles struct{ host *skillsHost }

// vol returns the volume's operations and the release that ends the lease on
// the installer.
func (f skillsFiles) vol(ctx context.Context) (*volume.Volume, func(), error) {
	release, err := f.host.lease(ctx)
	if err != nil {
		return nil, nil, err
	}
	v, err := f.host.running(ctx)
	if err != nil {
		release()
		return nil, nil, err
	}
	return v, release, nil
}

func (f skillsFiles) Stage(ctx context.Context, name string, files []skill.File) error {
	v, release, err := f.vol(ctx)
	if err != nil {
		return err
	}
	defer release()
	return v.Stage(ctx, name, files)
}

func (f skillsFiles) HashStaged(ctx context.Context, name string) (string, error) {
	v, release, err := f.vol(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return v.HashStaged(ctx, name)
}

func (f skillsFiles) Replace(ctx context.Context, name string) error {
	v, release, err := f.vol(ctx)
	if err != nil {
		return err
	}
	defer release()
	return v.Replace(ctx, name)
}

func (f skillsFiles) Remove(ctx context.Context, name string) error {
	v, release, err := f.vol(ctx)
	if err != nil {
		return err
	}
	defer release()
	return v.Remove(ctx, name)
}

func (f skillsFiles) Hash(ctx context.Context, name string) (string, error) {
	v, release, err := f.vol(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return v.Hash(ctx, name)
}

func (f skillsFiles) List(ctx context.Context) ([]string, error) {
	v, release, err := f.vol(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return v.List(ctx)
}
