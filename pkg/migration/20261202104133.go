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

type hirayamaWhatsAppRelay20261202104133 struct {
	ID          int64     `xorm:"pk not null"`
	Revision    int64     `xorm:"bigint not null"`
	WorkerState string    `xorm:"varchar(12) not null"`
	WorkerAt    time.Time `xorm:"null"`
	RequestID   string    `xorm:"varchar(32) not null"`
	PairUntil   time.Time `xorm:"null"`
	SealedQR    string    `xorm:"longtext not null"`
	QRExpiresAt time.Time `xorm:"null"`
}

func (hirayamaWhatsAppRelay20261202104133) TableName() string {
	return "hirayama_whatsapp_relay"
}

func init() {
	migrations = append(migrations, &xormigrate.Migration{
		ID:          "20261202104133",
		Description: "Store the dedicated Hirayama WhatsApp connector pairing state",
		Migrate: func(tx *xorm.Engine) error {
			return tx.Sync(hirayamaWhatsAppRelay20261202104133{}) //nolint:forbidigo // brand-new table owned by this migration
		},
		Rollback: func(tx *xorm.Engine) error {
			return tx.DropTables(hirayamaWhatsAppRelay20261202104133{})
		},
	})
}
