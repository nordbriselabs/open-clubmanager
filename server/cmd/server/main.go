package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/handlers"
	"github.com/nordbriselabs/open-clubmanager/server/internal/httpguard"
	"github.com/nordbriselabs/open-clubmanager/server/internal/logsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// bearerAuthRequired wraps the given handler so that requests must carry a
// valid JWT.
func bearerAuthRequired(jwtMw openapi.MiddlewareFunc, h http.HandlerFunc) http.HandlerFunc {
	return jwtMw(h).ServeHTTP
}

func main() {
	if code, asked := checkPortCommand(os.Args[1:], config.Load); asked {
		os.Exit(code)
	}
	if err := run(config.Load, portWait, make(chan os.Signal, 1)); err != nil {
		log.Fatalf("server failed: %v", err)
	}
}

// backgroundFunc is work that runs next to the requests until ctx ends.
type backgroundFunc func(ctx context.Context, api *handlers.API)

// backgroundSync refreshes the collaboration club (spec §18.2).
func backgroundSync(ctx context.Context, api *handlers.API) {
	api.Collab().Run(ctx)
}

// waitForBackground returns once the background work has ended, which done
// reports, or with an error when ctx ends first.
func waitForBackground(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("the background sync did not end in time: %w", ctx.Err())
	}
}

// run starts the server and returns after a shutdown signal on stop, or with
// an error if the port stays in use for wait or load fails.
func run(load func() (config.Config, error), wait time.Duration, stop chan os.Signal) error {
	return serve(load, wait, stop, backgroundSync)
}

// serve is run with the background work to start; tests replace it.
func serve(load func() (config.Config, error), wait time.Duration, stop chan os.Signal, background backgroundFunc) error {
	// Take the port before touching any database file and give it back last:
	// a second instance started by accident ends here, so it cannot undo or
	// clean up a restore the first one is working on. Requests that arrive
	// during the start wait until srv.Serve below.
	cfg, listener, err := takePort(load, wait)
	if err != nil {
		return err
	}
	defer listener.release()

	// Open the database if already configured (e.g. on subsequent launches).
	// A missing file is not created here, and an empty one not filled, so that
	// the first-run setup decides where the database lives, and later the user
	// (handlers.DatabaseExists).
	var conn *sql.DB
	var openErr error
	if cfg.DatabasePath != "" {
		sqlitePath := dbpkg.CleanPath(cfg.DatabasePath)
		// Before deciding on setup: a restore cut off half-way may have left
		// the database moved aside.
		recoverErr := handlers.RecoverInterruptedRestore(sqlitePath, time.Now())
		// The log names files without their directory, which usually holds the
		// name of the user (handlers.LogErr).
		if recoverErr != nil {
			log.Printf("warning: %v", handlers.LogErr(recoverErr, sqlitePath))
		}
		handlers.RemoveRestoreStaging(sqlitePath)
		if errors.Is(recoverErr, handlers.ErrPreviousDatabaseAside) {
			log.Printf("warning: the database stays closed until the previous one could be moved back")
		} else if errors.Is(recoverErr, dbpkg.ErrLink) {
			log.Printf("warning: the database stays closed until its link can be followed")
			openErr = recoverErr
		} else if misplaced := dbpkg.CheckMisplaced(sqlitePath); misplaced != nil {
			// The database is there, under the name an earlier version used.
			log.Printf("warning: the database stays closed: %v", misplaced)
			openErr = misplaced
		} else if there, existsErr := handlers.DatabaseExists(sqlitePath); errors.Is(existsErr, handlers.ErrEmptyWithJournal) {
			// Not a missing file: the journal may hold changes, and opening
			// the database would delete it.
			log.Printf("warning: sqlite database %s stays closed: %v", logsafe.Path(sqlitePath), handlers.LogErr(existsErr, sqlitePath))
			openErr = existsErr
		} else if existsErr != nil {
			log.Printf("warning: failed to stat sqlite database %s: %v", logsafe.Path(sqlitePath), logsafe.ErrWithoutFiles(existsErr, sqlitePath))
		} else if !there {
			// Nothing there, or only an empty file, which stays as it is.
			log.Printf("warning: sqlite database %s is missing; skipping auto-open to force setup", logsafe.Path(sqlitePath))
		} else if opened, dbErr := dbpkg.Open(context.Background(), sqlitePath); dbErr != nil {
			// A database from a newer app version stays closed and unchanged;
			// the API then answers DATABASE_TOO_NEW.
			log.Printf("warning: failed to open database: %v", handlers.LogErr(dbErr, sqlitePath))
			openErr = dbErr
		} else {
			conn = opened
			defer conn.Close()
			// Unencrypted copies of the database (kept by a restore,
			// before the pre-UUID migration or before a club replaced its
			// data) are deleted after 30 days, on the first start that opens
			// the database. Those with a time stamp in the future or without
			// a deadline get the current time.
			handlers.RemoveExpiredCopies(context.Background(), conn, sqlitePath, time.Now())
		}
	}

	router := chi.NewRouter()
	router.Use(httpguard.NoStore) // stays first, see there
	router.Use(middleware.RealIP)
	router.Use(middleware.RequestID)
	router.Use(middleware.Logger)
	router.Use(middleware.Recoverer)
	// Extra origins / host names come from the config file or, without being
	// persisted, from the environment (the dev scripts set the Vite origin).
	guard := httpguard.New(
		append(append([]string{}, cfg.AllowedOrigins...), httpguard.SplitList(os.Getenv("CORS_ALLOWED_ORIGINS"))...),
		append(append([]string{}, cfg.AllowedHosts...), httpguard.SplitList(os.Getenv("ALLOWED_HOSTS"))...),
	)
	router.Use(guard.Middleware)

	api := handlers.New(&cfg, conn)
	api.SetDatabaseOpenError(openErr)
	jwtAuth := auth.Middleware(cfg.JWTSecret, api.ValidateSession)
	api.MountAPI(router, auth.MiddlewareAllowing(cfg.JWTSecret, api.AllowAnonymous, api.ValidateSession))

	// Backup / restore endpoints are not part of the generated OpenAPI spec, so
	// they are wired up manually here with the same JWT auth enforcement.
	router.Post("/api/v2/system/backup", bearerAuthRequired(jwtAuth, api.BackupDatabase))
	router.Post("/api/v2/system/restore", bearerAuthRequired(jwtAuth, api.RestoreDatabase))
	// Journal files of the database that a start kept out of the way or took
	// over, for the notice in the UI.
	router.Get("/api/v2/system/kept-journals", bearerAuthRequired(jwtAuth, api.KeptJournals))

	// Proves to the check before the login that this is the app's own server.
	router.Get(identityPath, identityHandler(cfg.JWTSecret))

	// GDPR data export for a member (Art. 15/20), PDF or JSON.
	router.Get("/api/v2/members/{id}/data-export", bearerAuthRequired(jwtAuth, api.ExportMemberData))

	// Jubilees and honors (Jubiläen & Ehrungen).
	router.Get("/api/v2/jubilees", bearerAuthRequired(jwtAuth, api.ListJubilees))
	router.Get("/api/v2/honors", bearerAuthRequired(jwtAuth, api.ListHonors))
	router.Delete("/api/v2/honors/{id}", bearerAuthRequired(jwtAuth, api.DeleteHonor))
	router.Post("/api/v2/members/{id}/honors", bearerAuthRequired(jwtAuth, api.CreateHonor))
	router.Get("/api/v2/members/{id}/membership-adjustment", bearerAuthRequired(jwtAuth, api.GetMembershipAdjust))
	router.Put("/api/v2/members/{id}/membership-adjustment", bearerAuthRequired(jwtAuth, api.SetMembershipAdjust))

	// Qualifications and licences with expiry tracking.
	router.Get("/api/v2/qualification-types", bearerAuthRequired(jwtAuth, api.ListQualificationTypes))
	router.Post("/api/v2/qualification-types", bearerAuthRequired(jwtAuth, api.CreateQualificationType))
	router.Put("/api/v2/qualification-types/{id}", bearerAuthRequired(jwtAuth, api.UpdateQualificationType))
	router.Delete("/api/v2/qualification-types/{id}", bearerAuthRequired(jwtAuth, api.DeleteQualificationType))
	router.Get("/api/v2/qualification-types/{id}/notes", bearerAuthRequired(jwtAuth, api.ListQualificationNotes))
	router.Get("/api/v2/qualifications", bearerAuthRequired(jwtAuth, api.ListQualifications))
	router.Delete("/api/v2/qualifications/{id}", bearerAuthRequired(jwtAuth, api.DeleteQualification))
	router.Post("/api/v2/members/{id}/qualifications", bearerAuthRequired(jwtAuth, api.CreateQualification))
	router.Get("/api/v2/qualification-rules", bearerAuthRequired(jwtAuth, api.ListQualificationRules))
	router.Post("/api/v2/qualification-rules", bearerAuthRequired(jwtAuth, api.CreateQualificationRule))
	router.Delete("/api/v2/qualification-rules/{id}", bearerAuthRequired(jwtAuth, api.DeleteQualificationRule))

	// General meetings (Mitgliederversammlungen): details and agenda of
	// events of category assembly.
	router.Get("/api/v2/assemblies", bearerAuthRequired(jwtAuth, api.ListAssemblies))
	router.Get("/api/v2/assemblies/{eventId}", bearerAuthRequired(jwtAuth, api.GetAssembly))
	router.Put("/api/v2/assemblies/{eventId}", bearerAuthRequired(jwtAuth, api.UpdateAssembly))
	router.Post("/api/v2/assemblies/{eventId}/agenda-items", bearerAuthRequired(jwtAuth, api.CreateAgendaItem))
	router.Put("/api/v2/assemblies/{eventId}/agenda-items/{itemId}", bearerAuthRequired(jwtAuth, api.UpdateAgendaItem))
	router.Delete("/api/v2/assemblies/{eventId}/agenda-items/{itemId}", bearerAuthRequired(jwtAuth, api.DeleteAgendaItem))
	router.Put("/api/v2/assemblies/{eventId}/agenda-order", bearerAuthRequired(jwtAuth, api.ReorderAgenda))
	router.Get("/api/v2/assemblies/{eventId}/voting-roll", bearerAuthRequired(jwtAuth, api.GetVotingRoll))
	router.Get("/api/v2/assemblies/{eventId}/voting-roll/download", bearerAuthRequired(jwtAuth, api.DownloadVotingRoll))
	router.Get("/api/v2/assemblies/{eventId}/invitation", bearerAuthRequired(jwtAuth, api.AssemblyInvitation))
	router.Get("/api/v2/assemblies/{eventId}/minutes", bearerAuthRequired(jwtAuth, api.AssemblyMinutes))
	router.Get("/api/v2/assemblies/{eventId}/quorum", bearerAuthRequired(jwtAuth, api.GetQuorum))
	router.Get("/api/v2/assemblies/{eventId}/resolutions", bearerAuthRequired(jwtAuth, api.ListResolutions))
	router.Post("/api/v2/assemblies/{eventId}/agenda-items/{itemId}/resolutions", bearerAuthRequired(jwtAuth, api.CreateResolution))
	router.Put("/api/v2/assemblies/{eventId}/resolutions/{resolutionId}", bearerAuthRequired(jwtAuth, api.UpdateResolution))
	router.Delete("/api/v2/assemblies/{eventId}/resolutions/{resolutionId}", bearerAuthRequired(jwtAuth, api.DeleteResolution))
	router.Post("/api/v2/assemblies/{eventId}/resolutions/{resolutionId}/apply-election", bearerAuthRequired(jwtAuth, api.ApplyElection))

	// Tasks for the board and roles.
	router.Get("/api/v2/tasks", bearerAuthRequired(jwtAuth, api.ListTasks))
	router.Post("/api/v2/tasks", bearerAuthRequired(jwtAuth, api.CreateTask))
	router.Put("/api/v2/tasks/{id}", bearerAuthRequired(jwtAuth, api.UpdateTask))
	router.Delete("/api/v2/tasks/{id}", bearerAuthRequired(jwtAuth, api.DeleteTask))

	// Inventory condition, inspection/maintenance schedule and history.
	router.Get("/api/v2/inventory/maintenance", bearerAuthRequired(jwtAuth, api.ListMaintenanceStates))
	router.Delete("/api/v2/inventory/maintenance/{id}", bearerAuthRequired(jwtAuth, api.DeleteMaintenance))
	router.Put("/api/v2/inventory/items/{id}/status", bearerAuthRequired(jwtAuth, api.SetItemStatus))
	router.Get("/api/v2/inventory/items/{id}/maintenance", bearerAuthRequired(jwtAuth, api.ListItemMaintenance))
	router.Post("/api/v2/inventory/items/{id}/maintenance", bearerAuthRequired(jwtAuth, api.RecordMaintenance))

	// Attendance at event occurrences.
	router.Get("/api/v2/attendance/occurrences", bearerAuthRequired(jwtAuth, api.ListAttendanceOccurrences))
	router.Get("/api/v2/attendance/sheet", bearerAuthRequired(jwtAuth, api.GetAttendanceSheet))
	router.Put("/api/v2/attendance/sheet", bearerAuthRequired(jwtAuth, api.SetAttendance))
	router.Get("/api/v2/attendance/stats", bearerAuthRequired(jwtAuth, api.AttendanceStats))
	router.Get("/api/v2/attendance/export", bearerAuthRequired(jwtAuth, api.ExportAttendance))

	// Reports as PDF or CSV, built locally.
	router.Get("/api/v2/reports/inventory", bearerAuthRequired(jwtAuth, api.InventoryReport))
	router.Get("/api/v2/reports/members", bearerAuthRequired(jwtAuth, api.MemberListReport))
	router.Get("/api/v2/reports/cash", bearerAuthRequired(jwtAuth, api.CashReport))
	router.Get("/api/v2/reports/outstanding-fees", bearerAuthRequired(jwtAuth, api.OutstandingFeesReport))
	router.Get("/api/v2/reports/census", bearerAuthRequired(jwtAuth, api.CensusReport))

	// Print template for report PDFs (ADR 0007), local to this database.
	router.Get("/api/v2/print-template", bearerAuthRequired(jwtAuth, api.GetPrintTemplate))
	router.Put("/api/v2/print-template", bearerAuthRequired(jwtAuth, api.SavePrintTemplate))
	router.Get("/api/v2/print-template/logo", bearerAuthRequired(jwtAuth, api.GetPrintTemplateLogo))
	router.Put("/api/v2/print-template/logo", bearerAuthRequired(jwtAuth, api.UploadPrintTemplateLogo))
	router.Delete("/api/v2/print-template/logo", bearerAuthRequired(jwtAuth, api.DeletePrintTemplateLogo))
	router.Get("/api/v2/print-template/sample.pdf", bearerAuthRequired(jwtAuth, api.PrintTemplateSample))

	// Households (families) and guardians.
	router.Get("/api/v2/households", bearerAuthRequired(jwtAuth, api.ListHouseholds))
	router.Post("/api/v2/households", bearerAuthRequired(jwtAuth, api.CreateHousehold))
	router.Put("/api/v2/households/{id}", bearerAuthRequired(jwtAuth, api.UpdateHousehold))
	router.Delete("/api/v2/households/{id}", bearerAuthRequired(jwtAuth, api.DeleteHousehold))
	router.Get("/api/v2/members/{id}/guardians", bearerAuthRequired(jwtAuth, api.ListGuardians))
	router.Post("/api/v2/members/{id}/guardians", bearerAuthRequired(jwtAuth, api.CreateGuardian))
	router.Delete("/api/v2/guardians/{id}", bearerAuthRequired(jwtAuth, api.DeleteGuardian))

	// Recipients for e-mails and letters (BCC list, mailto:, CSV); nothing is sent.
	router.Get("/api/v2/mail-recipients", bearerAuthRequired(jwtAuth, api.ListMailRecipients))

	// SEPA direct debit runs (pain.008) for member fees.
	router.Get("/api/v2/sepa/creditor", bearerAuthRequired(jwtAuth, api.GetSEPACreditor))
	router.Put("/api/v2/sepa/creditor", bearerAuthRequired(jwtAuth, api.SetSEPACreditor))
	router.Get("/api/v2/sepa/candidates", bearerAuthRequired(jwtAuth, api.ListSEPACandidates))
	router.Get("/api/v2/sepa/runs", bearerAuthRequired(jwtAuth, api.ListSEPARuns))
	router.Post("/api/v2/sepa/runs", bearerAuthRequired(jwtAuth, api.CreateSEPARun))
	router.Get("/api/v2/sepa/runs/{id}/xml", bearerAuthRequired(jwtAuth, api.DownloadSEPARun))
	router.Post("/api/v2/sepa/runs/{id}/confirm", bearerAuthRequired(jwtAuth, api.ConfirmSEPARun))
	router.Delete("/api/v2/sepa/runs/{id}", bearerAuthRequired(jwtAuth, api.CancelSEPARun))
	router.Get("/api/v2/members/{id}/sepa-mandate", bearerAuthRequired(jwtAuth, api.GetSEPAMandate))
	router.Put("/api/v2/members/{id}/sepa-mandate", bearerAuthRequired(jwtAuth, api.SetSEPAMandate))

	// Fee models and billing runs (Beitragsmodelle & Sollstellung).
	router.Get("/api/v2/fee-models", bearerAuthRequired(jwtAuth, api.ListFeeModels))
	router.Post("/api/v2/fee-models", bearerAuthRequired(jwtAuth, api.CreateFeeModel))
	router.Get("/api/v2/fee-models/members", bearerAuthRequired(jwtAuth, api.ListMemberFeeModels))
	router.Put("/api/v2/fee-models/{id}", bearerAuthRequired(jwtAuth, api.UpdateFeeModel))
	router.Delete("/api/v2/fee-models/{id}", bearerAuthRequired(jwtAuth, api.DeleteFeeModel))
	router.Get("/api/v2/members/{id}/fee-model", bearerAuthRequired(jwtAuth, api.GetMemberFeeModel))
	router.Put("/api/v2/members/{id}/fee-model", bearerAuthRequired(jwtAuth, api.SetMemberFeeModel))
	router.Get("/api/v2/fee-runs", bearerAuthRequired(jwtAuth, api.ListFeeRuns))
	router.Post("/api/v2/fee-runs", bearerAuthRequired(jwtAuth, api.CreateFeeRun))
	router.Post("/api/v2/fee-runs/preview", bearerAuthRequired(jwtAuth, api.PreviewFeeRun))
	router.Delete("/api/v2/fee-runs/{id}", bearerAuthRequired(jwtAuth, api.DeleteFeeRun))

	// Payment reconciliation: imported bank transactions assigned to member fees.
	router.Get("/api/v2/reconciliation", bearerAuthRequired(jwtAuth, api.GetReconciliation))
	router.Post("/api/v2/reconciliation/confirm-certain", bearerAuthRequired(jwtAuth, api.ConfirmCertainReconciliations))
	router.Post("/api/v2/reconciliation/{id}/confirm", bearerAuthRequired(jwtAuth, api.ConfirmReconciliation))
	router.Post("/api/v2/reconciliation/{id}/dismiss", bearerAuthRequired(jwtAuth, api.DismissReconciliation))
	router.Post("/api/v2/reconciliation/{id}/reopen", bearerAuthRequired(jwtAuth, api.ReopenReconciliation))

	// Donation receipts (Zuwendungsbestätigungen) after the official template.
	router.Get("/api/v2/donations", bearerAuthRequired(jwtAuth, api.ListDonations))
	router.Get("/api/v2/donations/settings", bearerAuthRequired(jwtAuth, api.GetDonationSettings))
	router.Put("/api/v2/donations/settings", bearerAuthRequired(jwtAuth, api.SetDonationSettings))
	router.Get("/api/v2/donations/donors", bearerAuthRequired(jwtAuth, api.ListDonors))
	router.Post("/api/v2/donations/donors", bearerAuthRequired(jwtAuth, api.CreateDonor))
	router.Put("/api/v2/donations/donors/{id}", bearerAuthRequired(jwtAuth, api.UpdateDonor))
	router.Delete("/api/v2/donations/donors/{id}", bearerAuthRequired(jwtAuth, api.DeleteDonor))
	router.Get("/api/v2/donations/candidates", bearerAuthRequired(jwtAuth, api.ListDonationCandidates))
	router.Get("/api/v2/donations/receipts", bearerAuthRequired(jwtAuth, api.ListDonationReceipts))
	router.Post("/api/v2/donations/receipts", bearerAuthRequired(jwtAuth, api.CreateDonationReceipt))
	router.Post("/api/v2/donations/receipts/annual", bearerAuthRequired(jwtAuth, api.CreateAnnualDonationReceipts))
	router.Get("/api/v2/donations/receipts/pdf", bearerAuthRequired(jwtAuth, api.DownloadDonationReceipts))
	router.Get("/api/v2/donations/receipts/{id}/pdf", bearerAuthRequired(jwtAuth, api.DownloadDonationReceipts))
	router.Post("/api/v2/donations/receipts/{id}/duplicate", bearerAuthRequired(jwtAuth, api.DuplicateDonationReceipt))
	router.Post("/api/v2/donations/receipts/{id}/void", bearerAuthRequired(jwtAuth, api.VoidDonationReceipt))
	router.Put("/api/v2/donations/{id}", bearerAuthRequired(jwtAuth, api.SetDonation))
	router.Delete("/api/v2/donations/{id}", bearerAuthRequired(jwtAuth, api.RemoveDonation))

	// Chart statistics endpoint – extends the existing statistics API with
	// chart-ready time series and distribution data.
	router.Get("/api/v2/statistics/charts", bearerAuthRequired(jwtAuth, api.GetStatisticsCharts))

	// Refresh the collaboration club in the background (spec §18.2).
	backgroundCtx, stopBackground := context.WithCancel(context.Background())
	defer stopBackground()
	backgroundDone := make(chan struct{})
	go func() {
		defer close(backgroundDone)
		background(backgroundCtx, api)
	}()

	srv := &http.Server{
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("listening on %s", listenAddr(cfg))
	go func() {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server failed: %v", err)
		}
	}()

	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	// Requests and the background sync share one time limit, so a start that
	// waits for the port (portWait) still outlasts the shutdown.
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	// The sync is asked to end first, so it winds down while requests finish.
	stopBackground()
	if err := srv.Shutdown(ctx); err != nil {
		// Ends the process at once: a request may still be changing files, so
		// the port must not become free before that.
		log.Fatalf("graceful shutdown failed: %v", err)
	}
	// Only now the database is closed and the port given back (the deferred
	// calls above): until here the sync may still read and write.
	if err := waitForBackground(ctx, backgroundDone); err != nil {
		// As above: the sync may still be changing files, so the process ends
		// at once instead of closing the database under it.
		log.Fatalf("graceful shutdown failed: %v", err)
	}
	return nil
}
