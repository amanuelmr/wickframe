// SPDX-License-Identifier: AGPL-3.0-only

// Package script keeps users' scripts, custom indicators written in Starlark
// (ADR-0018). A script is private to its owner. The Service compiles every
// script it stores in the owner's worker, so the host never runs script code;
// see the runtime and worker packages.
package script

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	scriptrt "github.com/amanuelmr/wickframe/internal/script/runtime"
)

// Errors of the repository and service.
var (
	ErrNotFound        = errors.New("not found")
	ErrVersionMismatch = errors.New("version mismatch")
)

// IDPrefix starts the indicator ID of a script: "script:" and its ID.
const IDPrefix = "script:"

// Script is a user's script.
type Script struct {
	ID          id.ID
	Owner       id.ID
	Source      string
	Declaration scriptrt.Declaration
	// Disabled is why the script stopped at this version, if it has.
	Disabled  string
	Version   int32
	CreatedAt int64
	UpdatedAt int64
}

// Descriptor returns the script's indicator descriptor.
func (s Script) Descriptor() indicator.Descriptor {
	return s.Declaration.Descriptor(IDPrefix+s.ID.String(), int(s.Version))
}

// Repository stores scripts.
type Repository interface {
	CreateScript(ctx context.Context, s Script) error
	// Script returns an owner's script, or ErrNotFound.
	Script(ctx context.Context, owner, script id.ID) (Script, error)
	// Scripts returns an owner's scripts, oldest first.
	Scripts(ctx context.Context, owner id.ID) ([]Script, error)
	// UpdateScript stores s if the stored one is at version expected, or
	// returns ErrVersionMismatch, or ErrNotFound.
	UpdateScript(ctx context.Context, s Script, expected int32) error
	// DisableScript records why a script stopped at version, unless it has
	// changed since.
	DisableScript(ctx context.Context, script id.ID, version int32, reason string) error
	DeleteScript(ctx context.Context, owner, script id.ID) error
}

// Compiler compiles scripts in their owner's worker.
type Compiler interface {
	// Compile returns src's declaration, or a *scriptrt.Error.
	Compile(ctx context.Context, owner id.ID, src string) (scriptrt.Declaration, error)
}

// Service manages owners' scripts.
type Service struct {
	repo     Repository
	compiler Compiler
	clock    clock.Clock
	log      *slog.Logger
}

// NewService returns a Service.
func NewService(repo Repository, compiler Compiler, clk clock.Clock, log *slog.Logger) *Service {
	return &Service{repo: repo, compiler: compiler, clock: clk, log: log}
}

// Validate compiles src for owner and returns what it declares, or a
// *scriptrt.Error.
func (s *Service) Validate(ctx context.Context, owner id.ID, src string) (scriptrt.Declaration, error) {
	d, err := s.compiler.Compile(ctx, owner, src)
	if err != nil {
		return scriptrt.Declaration{}, fmt.Errorf("compile script: %w", err)
	}
	return d, nil
}

// Create compiles and stores a new script of owner's.
func (s *Service) Create(ctx context.Context, owner id.ID, src string) (Script, error) {
	d, err := s.Validate(ctx, owner, src)
	if err != nil {
		return Script{}, err
	}
	now := s.clock.Now()
	sc := Script{ID: id.New(now), Owner: owner, Source: src, Declaration: d, Version: 1, CreatedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli()}
	if err := s.repo.CreateScript(ctx, sc); err != nil {
		return Script{}, fmt.Errorf("create script: %w", err)
	}
	return sc, nil
}

// Update replaces the source of owner's script at version expected. A new
// version starts enabled.
func (s *Service) Update(ctx context.Context, owner, script id.ID, expected int32, src string) (Script, error) {
	sc, err := s.Get(ctx, owner, script)
	if err != nil {
		return Script{}, err
	}
	if sc.Version != expected {
		return Script{}, ErrVersionMismatch
	}
	if sc.Declaration, err = s.Validate(ctx, owner, src); err != nil {
		return Script{}, err
	}
	sc.Source, sc.Disabled = src, ""
	sc.Version++
	sc.UpdatedAt = s.clock.Now().UnixMilli()
	if err := s.repo.UpdateScript(ctx, sc, expected); err != nil {
		return Script{}, fmt.Errorf("update script: %w", err)
	}
	return sc, nil
}

// Get returns an owner's script.
func (s *Service) Get(ctx context.Context, owner, script id.ID) (Script, error) {
	sc, err := s.repo.Script(ctx, owner, script)
	if err != nil {
		return Script{}, fmt.Errorf("get script: %w", err)
	}
	return sc, nil
}

// List returns an owner's scripts.
func (s *Service) List(ctx context.Context, owner id.ID) ([]Script, error) {
	scs, err := s.repo.Scripts(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("list scripts: %w", err)
	}
	return scs, nil
}

// Delete removes an owner's script.
func (s *Service) Delete(ctx context.Context, owner, script id.ID) error {
	if err := s.repo.DeleteScript(ctx, owner, script); err != nil {
		return fmt.Errorf("delete script: %w", err)
	}
	return nil
}

// Disable records why a version of a script stopped, for its owner to see.
func (s *Service) Disable(ctx context.Context, script id.ID, version int32, reason string) {
	if err := s.repo.DisableScript(ctx, script, version, reason); err != nil {
		s.log.Error("record that a script stopped", "script", script, "error", err)
	}
}

// ParseID returns the script ID of an indicator ID, if it names a script.
func ParseID(indicatorID string) (id.ID, bool) {
	rest, ok := strings.CutPrefix(indicatorID, IDPrefix)
	if !ok {
		return id.ID{}, false
	}
	sc, err := id.Parse(rest)
	return sc, err == nil
}
