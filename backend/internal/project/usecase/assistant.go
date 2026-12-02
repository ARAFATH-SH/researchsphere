package usecase

import (
	"context"
	"errors"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/project/domain"
)

// The writing assistant (slice 26) reads project text through these, after it checked the
// caller's role with Authorize. They read the stored text, at most a few seconds behind live
// edits (NFR-10.1), and never another file than the one asked for.

// MainText is the project's main file path and text (AI-8.1). domain.ErrFileNotFound when no
// text file is at the main file's path; domain.ErrNotFound when there is no project.
func (s *Service) MainText(ctx context.Context, projectID string) (string, string, error) {
	if s.d.Files == nil {
		return "", "", errors.New("project: files are not configured")
	}
	main, err := s.d.Files.MainFile(ctx, projectID)
	if err != nil {
		return "", "", err
	}
	f, ok, err := s.d.Files.FileAt(ctx, projectID, main)
	if err != nil {
		return "", "", err
	}
	if !ok || f.Kind != domain.KindText {
		return "", "", domain.ErrFileNotFound
	}
	stored, err := s.d.Files.File(ctx, projectID, f.ID)
	if err != nil {
		return "", "", err
	}
	if stored.Content == nil {
		return f.Path, "", nil
	}
	return f.Path, *stored.Content, nil
}

// TextFileExists reports whether the project has a text file at path, matched as the file
// tree matches it (AI-7.3: a fix is offered only for a file that is still there).
func (s *Service) TextFileExists(ctx context.Context, projectID, path string) (bool, error) {
	if s.d.Files == nil {
		return false, errors.New("project: files are not configured")
	}
	f, ok, err := s.d.Files.FileAt(ctx, projectID, path)
	if err != nil {
		return false, err
	}
	return ok && f.Kind == domain.KindText && f.Path == path, nil
}
