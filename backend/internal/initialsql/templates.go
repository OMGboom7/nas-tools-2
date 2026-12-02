// Package initialsql contains the original NAS Tools preset data used at
// first start and by the filter template editor.
package initialsql

import _ "embed"

//go:embed init_filter.sql
var Filters string

//go:embed init_userrss_v3.sql
var RSSParsers string

// TransferUnknown creates the original unknown-media queue and its lookup indexes.
const TransferUnknown = `CREATE TABLE "TRANSFER_UNKNOWN" (
	"ID" INTEGER NOT NULL,
	"PATH" TEXT,
	"DEST" TEXT,
	"MODE" TEXT,
	"STATE" TEXT,
	PRIMARY KEY ("ID")
);
CREATE INDEX "ix_TRANSFER_UNKNOWN_PATH" ON "TRANSFER_UNKNOWN" ("PATH");
CREATE INDEX "ix_TRANSFER_UNKNOWN_STATE" ON "TRANSFER_UNKNOWN" ("STATE");`
