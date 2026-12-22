package handlers

import (
	"fmt"
	"net/http"
	"time"

	"github.com/stackrox/rox/central/certs/export"
	"github.com/stackrox/rox/central/systeminfo/listener"
	"github.com/stackrox/rox/pkg/defaults/accesscontrol"
	"github.com/stackrox/rox/pkg/grpc/authz/user"
	"github.com/stackrox/rox/pkg/grpc/routes"
	"github.com/stackrox/rox/pkg/httputil"
	"github.com/stackrox/rox/pkg/logging"
)

const (
	certFileFormat = "cert_backup_2006_01_02_15_04_05.zip"
)

var (
	log = logging.LoggerForModule()
)

// KeyBackupRoutes registers the Admin-only backup routes that export signing keys.
func KeyBackupRoutes(fullBackup, certsOnlyBackup http.Handler) []routes.CustomRoute {
	adminOnly := user.WithRole(accesscontrol.Admin)
	return []routes.CustomRoute{
		{
			Route:         "/api/extensions/backup",
			Authorizer:    adminOnly,
			ServerHandler: fullBackup,
			Compression:   true,
		},
		{
			Route:         "/api/extensions/certs/backup",
			Authorizer:    adminOnly,
			ServerHandler: certsOnlyBackup,
			Compression:   true,
		},
	}
}

// BackupCerts is a handler that writes a consistent view of the certs to the HTTP response.
func BackupCerts(backupListener listener.BackupListener) http.Handler {
	return dumpCerts(backupListener)
}

func dumpCerts(backupListener listener.BackupListener) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		log.Info("Starting cert backup ...")
		filename := time.Now().Format(certFileFormat)

		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", filename))

		if err := export.BackupCerts(req.Context(), backupListener, w); err != nil {
			httputil.WriteErrorf(w, http.StatusInternalServerError, "could not create cert backup: %v", err)
			return
		}
		log.Info("Cert backup completed")
	}
}
