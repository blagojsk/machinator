package hub

import (
	"context"
	"errors"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// previewRemoved is the removal rule for a preview's containers: a container whose compose project ends in an
// application id left a report on purpose when a removing preview names that application, or when the hub finished
// removing that application from this host within the window. A stack the hub did not remove is never silenced, and a
// database's container is the database rule's alone. Ingest asks under removalEndMu, which the finish holds while
// it writes the record.
func (s *Service) previewRemoved(ctx context.Context, host model.Host, container model.Container) bool {
	if _, database := model.DatabaseIDFromContainer(container.Name); database {
		return false
	}
	id, ok := composeProjectTrailingID(container.Labels[composeProjectLabel])
	if !ok {
		return false
	}
	if _, err := s.st.Org(host.OrgID).RemovingPreviewByApplication(ctx, id); err == nil {
		return true
	} else if !errors.Is(err, store.ErrNotFound) {
		s.log.Error("hub: ingest: preview record", "application", id, "error", err)
		return false
	}
	return s.removedWithinWindow(finishedKey{kind: finishedPreview, org: host.OrgID, host: host.ID, subject: id})
}
