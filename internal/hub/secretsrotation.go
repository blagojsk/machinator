package hub

import (
	"context"
	"errors"
	"fmt"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// startSecretsRotation runs one pass of the secrets rotation on a goroutine of its own, unless one is in flight:
// re-encrypting a large hub must not hold the offline check and the deploy dispatch of Run's select.
func (s *Service) startSecretsRotation(ctx context.Context) {
	select {
	case <-s.secretsRotating:
	default:
		return
	}
	go func() {
		defer func() { s.secretsRotating <- struct{}{} }()
		_ = s.AdvanceSecretsRotation(ctx, store.StartedBySchedule)
	}()
}

// reloadSecretsKeys reads secrets_keys again, so a hub that only writes learns of a key another process made active.
func (s *Service) reloadSecretsKeys(ctx context.Context) {
	if err := s.st.ReloadKeys(ctx); err != nil {
		s.log.Error("hub: reload secrets keys", "error", err)
	}
}

// AdvanceSecretsRotation takes the rotation of the hub's data key as far as the database says it has come. actor is
// who a rotation started now is recorded as: the schedule starts one only when SecretsRotateEvery is set and the
// active data key is that old. On a hub in direct mode it does nothing.
func (s *Service) AdvanceSecretsRotation(ctx context.Context, actor string) error {
	state, err := s.st.RotationState(ctx)
	if errors.Is(err, store.ErrNotWrapped) {
		return nil
	}
	if err != nil {
		return err
	}
	startBy := ""
	if s.secretsRotateEvery > 0 && !state.Rotating && s.now().Sub(state.CreatedAt) >= s.secretsRotateEvery {
		startBy = actor
	}
	adv, err := s.st.AdvanceRotation(ctx, startBy, s.recordRotation)
	if errors.Is(err, store.ErrRotationRunning) {
		return nil
	}
	if adv.Started {
		s.log.Info("hub: secrets rotation started", "generation", adv.Generation, "started_by", startBy)
	}
	if adv.Passed || adv.Pass.Users > 0 || len(adv.Pass.Organizations) > 0 {
		s.log.Info("hub: secrets pass", "generation", adv.Generation, "rows", adv.Pass.Moved(), "second_factors",
			adv.Pass.Users)
	}
	if adv.Retired {
		s.log.Info("hub: previous secrets key retired", "generation", adv.Generation-1)
	}
	if err != nil {
		s.log.Error("hub: secrets rotation", "generation", adv.Generation, "error", err)
		return fmt.Errorf("generation %d: %w", adv.Generation, err)
	}
	return nil
}

// recordRotation writes one organization's action event for a rotation, naming whoever started it.
func (s *Service) recordRotation(ctx context.Context, orgID string, generation int, startedBy string) error {
	return s.Emit(ctx, orgID, model.Event{
		Kind:     model.EventAction,
		Subject:  "secrets key",
		Message:  fmt.Sprintf("secrets re-encrypted under data key generation %d", generation),
		Severity: model.Info,
		Actor:    startedBy,
	})
}
