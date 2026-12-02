// Vikunja is a to-do list application to facilitate your life.
// Copyright 2018-present Vikunja and contributors. All rights reserved.
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package migration

import (
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"

	"github.com/stretchr/testify/require"
)

func TestHirayamaWhatsAppMessageMigration(t *testing.T) {
	engine, err := db.CreateTestEngine()
	require.NoError(t, err)
	for _, migration := range migrations {
		if migration.ID != "20261202113350" {
			continue
		}
		require.NoError(t, migration.Migrate(engine))
		t.Cleanup(func() { require.NoError(t, migration.Rollback(engine)) })

		row, err := models.EnqueueHirayamaWhatsAppMessage(t.Context(), models.HirayamaWhatsAppMessage{
			RequestID: "first", SealedPayload: "fixture-only",
		})
		require.NoError(t, err)
		require.Equal(t, models.HirayamaWhatsAppQueued, row.State)
		// The migrated unique index must enforce the active slot independently
		// of model-level reads and business logic.
		duplicateSlot := row
		duplicateSlot.RequestID = "duplicate-slot"
		_, err = engine.Insert(&duplicateSlot)
		require.Error(t, err)

		claim, err := models.ClaimHirayamaWhatsAppMessage(t.Context())
		require.NoError(t, err)
		require.Equal(t, "first", claim.RequestID)
		require.Equal(t, "fixture-only", claim.SealedPayload)
		require.NoError(t, models.CompleteHirayamaWhatsAppMessage(t.Context(), claim.RequestID, models.HirayamaWhatsAppAccepted))
		closed, found, err := models.ReadHirayamaWhatsAppMessage(t.Context(), claim.RequestID)
		require.NoError(t, err)
		require.True(t, found)
		require.Nil(t, closed.ActiveSlot)
		require.Empty(t, closed.SealedPayload)

		_, err = models.EnqueueHirayamaWhatsAppMessage(t.Context(), models.HirayamaWhatsAppMessage{RequestID: "second"})
		require.NoError(t, err)
		_, err = models.EnqueueHirayamaWhatsAppMessage(t.Context(), models.HirayamaWhatsAppMessage{RequestID: "third"})
		require.ErrorIs(t, err, models.ErrHirayamaWhatsAppMessageBusy)
		return
	}
	t.Fatal("WhatsApp outbox migration is not registered")
}
