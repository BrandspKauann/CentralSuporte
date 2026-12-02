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
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"

	"github.com/stretchr/testify/require"
)

func TestHirayamaWhatsAppRelayMigration(t *testing.T) {
	engine, err := db.CreateTestEngine()
	require.NoError(t, err)
	for _, migration := range migrations {
		if migration.ID != "20261202104133" {
			continue
		}
		require.NoError(t, migration.Migrate(engine))
		t.Cleanup(func() {
			require.NoError(t, migration.Rollback(engine))
		})

		when := time.Now().UTC().Truncate(time.Second)
		_, err := engine.Insert(&models.HirayamaWhatsAppRelay{
			ID: 1, Revision: 1, WorkerState: "close", WorkerAt: when,
		})
		require.NoError(t, err)
		stored, err := models.ReadHirayamaWhatsAppRelay(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 1, stored.Revision)
		require.Equal(t, "close", stored.WorkerState)
		require.WithinDuration(t, when, stored.WorkerAt, time.Second)
		require.True(t, stored.PairUntil.IsZero())
		return
	}
	t.Fatal("WhatsApp relay migration is not registered")
}
