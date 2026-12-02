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
	"time"

	"src.techknowlogick.com/xormigrate"
	"xorm.io/xorm"
)

type hirayamaWhatsAppMessage20261202113350 struct {
	RequestID     string    `xorm:"pk varchar(36) not null"`
	State         string    `xorm:"varchar(12) not null"`
	Fingerprint   string    `xorm:"varchar(64) not null"`
	SealedPayload string    `xorm:"longtext not null"`
	ActiveSlot    *int64    `xorm:"unique null"`
	ExpiresAt     time.Time `xorm:"not null"`
}

func (hirayamaWhatsAppMessage20261202113350) TableName() string {
	return "hirayama_whatsapp_message"
}

func init() {
	migrations = append(migrations, &xormigrate.Migration{
		ID:          "20261202113350",
		Description: "Create the dedicated Hirayama WhatsApp message outbox",
		Migrate: func(tx *xorm.Engine) error {
			return tx.Sync(hirayamaWhatsAppMessage20261202113350{}) //nolint:forbidigo // this migration creates a new table
		},
		Rollback: func(tx *xorm.Engine) error {
			return tx.DropTables(hirayamaWhatsAppMessage20261202113350{})
		},
	})
}
