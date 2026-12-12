package httpapi

import (
	"fmt"
	"net/http"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
)

// backupWriteTimeout replaces the server-wide WriteTimeout for the export
// route only, because a large export legitimately takes longer to stream.
const backupWriteTimeout = 10 * time.Minute

func newBackupHeader(now time.Time, source string) store.BackupHeader {
	return store.BackupHeader{
		SchemaVersion: 1,
		GeneratedAt:   now,
		Source:        source,
		Timezone:      now.Location().String(),
	}
}

func backupFilename(now time.Time) string {
	return fmt.Sprintf("fibrex-backup-%s.json", now.Format("2006-01-02-150405"))
}

// backupResponseWriter sends the attachment headers on the first write, so an
// error before any data is produced can still be reported as a clean 500.
type backupResponseWriter struct {
	w          http.ResponseWriter
	controller *http.ResponseController
	filename   string
	started    bool
}

func (b *backupResponseWriter) Write(data []byte) (int, error) {
	if !b.started {
		b.started = true
		b.w.Header().Set("Content-Type", "application/json")
		b.w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, b.filename))
		b.w.WriteHeader(http.StatusOK)
	}
	return b.w.Write(data)
}

func (b *backupResponseWriter) Flush() error {
	if !b.started {
		return nil
	}
	return b.controller.Flush()
}

// exportBackup streams a JSON data export. It is not a restorable backup; the
// README points to `make backup` / `make restore` (pg_dump) for that.
func (a *api) exportBackup(w http.ResponseWriter, r *http.Request) {
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Now().Add(backupWriteTimeout)); err != nil {
		a.logger.Warn("extend backup write deadline", "error", err)
	}
	now := time.Now().In(a.cfg.Timezone)
	out := &backupResponseWriter{w: w, controller: controller, filename: backupFilename(now)}
	source := a.dataSource(r.Context())
	header := newBackupHeader(now, source)
	if err := a.store.ExportBackup(r.Context(), out, header, source); err != nil {
		a.logger.Error("export local backup", "error", err)
		if !out.started {
			writeJSON(w, 500, map[string]string{"error": "export local backup"})
			return
		}
		// Headers and part of the body are already sent. Abort the connection so
		// the client sees a failed download rather than a truncated file.
		panic(http.ErrAbortHandler)
	}
}
