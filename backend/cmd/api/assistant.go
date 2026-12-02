package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	assistantpg "github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/adapter/postgres"
	assistantdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/domain"
	assistantusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/usecase"
	compiledomain "github.com/ARAFATH-SH/researchsphere/backend/internal/compile/domain"
	compileusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/compile/usecase"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/config"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/llm"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/postgres"
	projectdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/project/domain"
	projectusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/project/usecase"
)

// newAssistantModel is the configured language model (docs/decisions.md 2026-12-01), nil
// when ASSISTANT_BASE_URL is empty: the assistant then answers assistant_unavailable and
// nothing else changes (NFR-10.2).
func newAssistantModel(cfg config.Assistant, logger *slog.Logger) assistantdomain.Model {
	if !cfg.Enabled {
		return nil
	}
	return assistantLLM{c: llm.New(llm.Config{
		BaseURL: cfg.BaseURL, Model: cfg.Model, APIKey: cfg.APIKey, Timeout: cfg.Timeout,
		MaxTokens: cfg.MaxOutputTokens, Temperature: cfg.Temperature, JSONMode: cfg.JSONMode, Logger: logger,
	})}
}

// newAssistant wires the writing assistant (slice 26): the project module answers who may
// use it and reads the main file, the compile module gives the first error and its lines.
func newAssistant(pool *pgxpool.Pool, cfg config.Assistant, model assistantdomain.Model, projects *projectusecase.Service,
	compiles *compileusecase.Service, logger *slog.Logger) *assistantusecase.Service {
	return assistantusecase.New(assistantusecase.Deps{
		Store:     assistantpg.NewStore(pool),
		Tx:        postgres.NewTransactor(pool),
		Access:    assistantAccess{projects: projects},
		Compiles:  assistantCompiles{compiles: compiles},
		Documents: assistantDocuments{projects: projects},
		Model:     model,
		Logger:    logger,
		Now:       time.Now,
		Config: assistantusecase.Config{
			Provider: cfg.ProviderName, Model: cfg.Model, DailyLimit: cfg.DailyLimit,
			DraftInputTokens: cfg.DraftInputTokens, MaxOutputTokens: cfg.MaxOutputTokens,
		},
	})
}

// assistantLLM is the OpenAI-compatible client as the assistant's Model.
type assistantLLM struct {
	c *llm.Client
}

var _ assistantdomain.Model = assistantLLM{}

func (m assistantLLM) Complete(ctx context.Context, p assistantdomain.Prompt) (string, error) {
	return m.c.Complete(ctx, llm.Request{System: p.System, User: p.User, MaxTokens: p.MaxTokens, JSON: p.JSON})
}

// assistantAccess answers with the project row "Compile, use the assistant, edit the
// abstract" (SRS 2.3): editors and the owner.
type assistantAccess struct {
	projects *projectusecase.Service
}

var _ assistantdomain.Access = assistantAccess{}

func (a assistantAccess) Authorize(ctx context.Context, userID, projectID string) error {
	err := a.projects.Authorize(ctx, userID, projectID, projectdomain.ActCompile)
	var suspended *projectdomain.SuspendedError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, projectdomain.ErrNotFound):
		return assistantdomain.ErrNotFound
	case errors.Is(err, projectdomain.ErrForbidden):
		return assistantdomain.ErrForbidden
	case errors.As(err, &suspended):
		return &assistantdomain.SuspendedError{Reason: suspended.Reason, Until: suspended.Until}
	}
	return err
}

// assistantCompiles reads a compile's first error and its lines from the compile module.
type assistantCompiles struct {
	compiles *compileusecase.Service
}

var _ assistantdomain.Compiles = assistantCompiles{}

func (c assistantCompiles) FirstError(ctx context.Context, projectID, compileID string) (assistantdomain.CompileError, error) {
	fe, err := c.compiles.FirstError(ctx, projectID, compileID)
	if errors.Is(err, compiledomain.ErrNotFound) {
		return assistantdomain.CompileError{}, assistantdomain.ErrCompileNotFound
	}
	if err != nil {
		return assistantdomain.CompileError{}, err
	}
	if fe.Status.Active() || fe.Error == nil {
		return assistantdomain.CompileError{}, assistantdomain.ErrNoError
	}
	out := assistantdomain.CompileError{Message: fe.Error.Message, File: fe.Error.File, Line: fe.Error.Line}
	if w := fe.Context; w != nil && fe.Error.File != nil && w.File == *fe.Error.File {
		out.Context = &assistantdomain.ErrorContext{File: w.File, Line: w.Line, StartLine: w.StartLine, Lines: w.Lines, Cut: w.Cut}
	}
	return out, nil
}

// assistantDocuments reads the project's text from the project module.
type assistantDocuments struct {
	projects *projectusecase.Service
}

var _ assistantdomain.Documents = assistantDocuments{}

func (d assistantDocuments) MainText(ctx context.Context, projectID string) (string, string, error) {
	path, text, err := d.projects.MainText(ctx, projectID)
	switch {
	case errors.Is(err, projectdomain.ErrFileNotFound):
		return "", "", assistantdomain.ErrMainFileMissing
	case errors.Is(err, projectdomain.ErrNotFound):
		return "", "", assistantdomain.ErrNotFound
	}
	return path, text, err
}

func (d assistantDocuments) TextFileExists(ctx context.Context, projectID, path string) (bool, error) {
	return d.projects.TextFileExists(ctx, projectID, path)
}
