package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cookiejar"
	"github.com/s8a-uk/icloud-cli/internal/icloud/services"
)

// AuthStatus returns saved session state and cookie/trust deadlines (optionally validating online).
func (a *App) AuthStatus(ctx context.Context, account string, checkOnline bool) (map[string]any, error) {
	store := a.store(account)
	var out map[string]any
	err := store.WithLock(lockTimeout, func() error {
		data, jar, existed, err := store.Load()
		if err != nil {
			return err
		}
		jar.SetNow(a.now)

		validatedOnline := false
		authenticated := existed && data.SessionToken != ""

		if checkOnline {
			if !existed {
				return apperr.Auth("not_authenticated", "no saved session found", 0)
			}
			client := a.newAuthClient(data, jar)
			vr, err := client.Validate(ctx)
			if err != nil {
				return err
			}
			validatedOnline = true
			authenticated = vr.Trusted
			if err := store.Save(data, jar); err != nil {
				return err
			}
		}

		now := a.now()
		cookieInfo := func(st cookiejar.CookiePresence) map[string]any {
			if !st.Present {
				return map[string]any{"present": false}
			}
			m := map[string]any{"present": true}
			if st.HasExpiry {
				m["expires_at"] = st.Expires.UTC().Format(time.RFC3339)
			}
			return m
		}

		out = map[string]any{
			"account":                   account,
			"authenticated":             authenticated,
			"validated_online":          validatedOnline,
			"requires_2fa":              !jar.SigninTrustStatus().Present, // the next sign-in, not the current session
			"trust_token_sha256_prefix": data.TrustTokenPrefix12(),
			"cookies": map[string]any{
				"des_signin_trust": cookieInfo(jar.SigninTrustStatus()),
				"hsa_trust":        cookieInfo(jar.HSATrustStatus()),
				"webauth_token":    cookieInfo(jar.WebAuthStatus()),
			},
		}
		if dl, src, ok := jar.TrustDeadline(); ok {
			out["trust_deadline"] = dl.UTC().Format(time.RFC3339)
			out["trust_deadline_source"] = src
			out["trust_remaining_seconds"] = int64(dl.Sub(now).Seconds())
		}
		if !data.LastValidatedAt.IsZero() {
			out["last_validated_at"] = data.LastValidatedAt.UTC().Format(time.RFC3339)
		}
		if !data.LastTrustedAt.IsZero() {
			out["last_trusted_at"] = data.LastTrustedAt.UTC().Format(time.RFC3339)
		}
		return nil
	})
	return out, err
}

// Doctor diagnoses session health, trust deadline, and available webservices.
func (a *App) Doctor(ctx context.Context, account string, offline bool) (map[string]any, error) {
	store := a.store(account)
	var out map[string]any
	err := store.WithLock(lockTimeout, func() error {
		data, jar, existed, err := store.Load()
		if err != nil {
			return err
		}
		jar.SetNow(a.now)

		validatedOnline := false
		okStatus := existed
		var onlineErr string

		if existed && !offline {
			client := a.newAuthClient(data, jar)
			vr, err := client.Validate(ctx)
			if err != nil {
				okStatus = false
				onlineErr = err.Error()
			} else {
				validatedOnline = true
				okStatus = vr.Trusted
				_ = store.Save(data, jar)
			}
		}

		wsNames := make([]string, 0, len(data.Webservices))
		for k := range data.Webservices {
			wsNames = append(wsNames, k)
		}
		sort.Strings(wsNames)

		out = map[string]any{
			"account":           account,
			"ok":                okStatus,
			"session_exists":    existed,
			"validated_online":  validatedOnline,
			"webservices_count": len(wsNames),
			"webservices":       wsNames,
		}
		if onlineErr != "" {
			out["online_error"] = onlineErr
		}
		if dl, src, ok := jar.TrustDeadline(); ok {
			out["trust_deadline"] = dl.UTC().Format(time.RFC3339)
			out["trust_deadline_source"] = src
		}
		return nil
	})
	return out, err
}

// AccountStorage returns iCloud storage quota and usage.
func (a *App) AccountStorage(ctx context.Context, account string) (*services.StorageUsage, error) {
	var out *services.StorageUsage
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewAccountService(client)
		if err != nil {
			return err
		}
		out, err = svc.Storage(ctx)
		return err
	})
	return out, err
}

func (a *App) AccountPlan(ctx context.Context, account string) (map[string]any, error) {
	var out map[string]any
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewAccountService(client)
		if err != nil {
			return err
		}
		out, err = svc.SummaryPlan(ctx)
		return err
	})
	return out, err
}

// AccountDevices returns paired Apple devices on the account.
func (a *App) AccountDevices(ctx context.Context, account string) ([]services.AccountDevice, error) {
	var out []services.AccountDevice
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewAccountService(client)
		if err != nil {
			return err
		}
		out, err = svc.Devices(ctx)
		return err
	})
	return out, err
}

// AccountFamily returns Family Sharing members.
func (a *App) AccountFamily(ctx context.Context, account string) ([]services.FamilyMember, error) {
	var out []services.FamilyMember
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewAccountService(client)
		if err != nil {
			return err
		}
		out, err = svc.Family(ctx)
		return err
	})
	return out, err
}

// withFindMy executes a Find My operation. Find My asks for re-authentication (450/421) within the hour;
// the saved session_token is tried first, then the password if pwProvider supplies one.
func (a *App) withFindMy(ctx context.Context, account string, pwProvider PasswordProvider, fn func(svc *services.FindMyService) error) error {
	store := a.store(account)
	return store.WithLock(lockTimeout, func() error {
		data, jar, existed, err := store.Load()
		if err != nil {
			return err
		}
		if !existed {
			return apperr.Auth("not_authenticated", "no saved session found; run 'icloud auth login' first", 0)
		}
		client := a.newAuthClient(data, jar)
		svc, err := services.NewFindMyService(client)
		if err != nil {
			return err
		}

		err = fn(svc)
		if err == nil {
			return store.Save(data, jar)
		}

		ae := apperr.As(err)
		if ae.Code != "findmy_reauth_required" {
			return err
		}
		if tokenErr := client.AccountLogin(ctx); tokenErr == nil {
			if svc, err = services.NewFindMyService(client); err == nil {
				err = fn(svc)
			}
			if saveErr := store.Save(data, jar); saveErr != nil {
				return saveErr
			}
			if err == nil || apperr.As(err).Code != "findmy_reauth_required" {
				return err
			}
		} else if ctx.Err() != nil {
			return tokenErr
		} else if apperr.As(tokenErr).Retryable {
			err = tokenErr // reported when there is no password to try
		}
		if pwProvider == nil {
			return err
		}
		pw, hasPw, pwErr := pwProvider()
		if pwErr != nil {
			return pwErr
		}
		if !hasPw {
			return err
		}
		oneErr := client.OneFactorLogin(ctx, "find", pw)
		if oneErr != nil {
			loginRes, loginErr := client.Login(ctx, pw, auth.LoginOptions{Force: false})
			if loginErr != nil {
				return withOneFactorCause(loginErr, oneErr)
			}
			if loginRes.Requires2FA {
				return withOneFactorCause(apperr.Auth("two_factor_required", "Find My re-authentication requires 2FA", 409).
					WithHint("run: icloud auth login --force"), oneErr)
			}
		}
		svc, err = services.NewFindMyService(client)
		if err != nil {
			return withOneFactorCause(err, oneErr)
		}
		if err := fn(svc); err != nil {
			return withOneFactorCause(err, oneErr)
		}
		if oneErr != nil && a.cfg.Stderr != nil {
			fmt.Fprintf(a.cfg.Stderr, "note: Find My re-authenticated with a full SRP login; %s\n", oneFactorCause(oneErr))
		}
		return store.Save(data, jar)
	})
}

// oneFactorCause gives only the code and HTTP status, not Apple's message.
func oneFactorCause(oneErr error) string {
	ae := apperr.As(oneErr)
	return fmt.Sprintf("one-factor login failed first (%s, HTTP %d)", ae.Code, ae.HTTPStatus)
}

// withOneFactorCause adds why the SRP login was needed to an error that followed it.
func withOneFactorCause(err, oneErr error) error {
	if oneErr == nil {
		return err
	}
	ae := *apperr.As(err)
	ae.Message += "; " + oneFactorCause(oneErr)
	return &ae
}

func (a *App) DevicesList(ctx context.Context, account string, withFamily, locate bool, pwProvider PasswordProvider) ([]services.FindMyDevice, error) {
	var out []services.FindMyDevice
	err := a.withFindMy(ctx, account, pwProvider, func(svc *services.FindMyService) error {
		var err error
		out, err = svc.ListDevices(ctx, withFamily, locate)
		return err
	})
	return out, err
}

func (a *App) DevicesFind(ctx context.Context, account, query string, withFamily, locate bool, pwProvider PasswordProvider) (*services.FindMyDevice, error) {
	var out *services.FindMyDevice
	err := a.withFindMy(ctx, account, pwProvider, func(svc *services.FindMyService) error {
		var err error
		out, err = svc.FindDevice(ctx, query, withFamily, locate)
		return err
	})
	return out, err
}

func (a *App) DevicesPlaySound(ctx context.Context, account, query, subject string, pwProvider PasswordProvider) (*services.FindMyDevice, error) {
	var dev *services.FindMyDevice
	err := a.withFindMy(ctx, account, pwProvider, func(svc *services.FindMyService) error {
		var err error
		dev, err = svc.FindDevice(ctx, query, true, false)
		if err != nil {
			return err
		}
		return svc.PlaySound(ctx, dev.ID, subject)
	})
	return dev, err
}

func (a *App) DevicesDisplayMessage(ctx context.Context, account, query, subject, message string, sound, vibrate, strobe bool, pwProvider PasswordProvider) (*services.FindMyDevice, error) {
	var dev *services.FindMyDevice
	err := a.withFindMy(ctx, account, pwProvider, func(svc *services.FindMyService) error {
		var err error
		dev, err = svc.FindDevice(ctx, query, true, false)
		if err != nil {
			return err
		}
		return svc.DisplayMessage(ctx, dev.ID, subject, message, sound, vibrate, strobe)
	})
	return dev, err
}

func (a *App) DevicesLostMode(ctx context.Context, account, query, phone, message, passcode string, pwProvider PasswordProvider) (*services.FindMyDevice, error) {
	var dev *services.FindMyDevice
	err := a.withFindMy(ctx, account, pwProvider, func(svc *services.FindMyService) error {
		var err error
		dev, err = svc.FindDevice(ctx, query, true, false)
		if err != nil {
			return err
		}
		return svc.LostMode(ctx, dev.ID, phone, message, passcode)
	})
	return dev, err
}

func (a *App) DriveList(ctx context.Context, account, path string) ([]services.DriveItem, error) {
	var out []services.DriveItem
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewDriveService(client)
		if err != nil {
			return err
		}
		node, err := svc.ResolvePath(ctx, path)
		if err != nil {
			return err
		}
		out = node.Items
		return nil
	})
	return out, err
}

func (a *App) DriveMkdir(ctx context.Context, account, parent, name string) error {
	return a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewDriveService(client)
		if err != nil {
			return err
		}
		p, err := svc.ResolvePath(ctx, parent)
		if err != nil {
			return err
		}
		_, err = svc.CreateFolder(ctx, p.DriveWSID, name)
		return err
	})
}

func (a *App) DriveRename(ctx context.Context, account, path, newName string) error {
	return a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewDriveService(client)
		if err != nil {
			return err
		}
		node, err := svc.ResolvePath(ctx, path)
		if err != nil {
			return err
		}
		_, err = svc.Rename(ctx, node.DriveWSID, node.ETag, newName)
		return err
	})
}

func (a *App) DriveTrash(ctx context.Context, account, path string) error {
	return a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewDriveService(client)
		if err != nil {
			return err
		}
		node, err := svc.ResolvePath(ctx, path)
		if err != nil {
			return err
		}
		_, err = svc.MoveToTrash(ctx, node.DriveWSID, node.ETag)
		return err
	})
}

func (a *App) DriveMove(ctx context.Context, account, srcPath, destFolder string) error {
	return a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewDriveService(client)
		if err != nil {
			return err
		}
		src, err := svc.ResolvePath(ctx, srcPath)
		if err != nil {
			return err
		}
		dst, err := svc.ResolvePath(ctx, destFolder)
		if err != nil {
			return err
		}
		_, err = svc.Move(ctx, src.DriveWSID, src.ETag, dst.DriveWSID)
		return err
	})
}

func (a *App) DriveTrashList(ctx context.Context, account string) ([]services.DriveItem, error) {
	var out []services.DriveItem
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewDriveService(client)
		if err != nil {
			return err
		}
		out, err = svc.ListTrash(ctx)
		return err
	})
	return out, err
}

func (a *App) DriveRecover(ctx context.Context, account, query string) (*services.DriveItem, error) {
	var item *services.DriveItem
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewDriveService(client)
		if err != nil {
			return err
		}
		it, err := svc.FindTrashItem(ctx, query)
		if err != nil {
			return err
		}
		if _, err := svc.RecoverFromTrash(ctx, it.DriveWSID, it.ETag); err != nil {
			return err
		}
		item = it
		return nil
	})
	return item, err
}

func (a *App) DriveDeleteForever(ctx context.Context, account, query string) (*services.DriveItem, error) {
	var item *services.DriveItem
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewDriveService(client)
		if err != nil {
			return err
		}
		it, err := svc.FindTrashItem(ctx, query)
		if err != nil {
			return err
		}
		if _, err := svc.DeleteForeverFromTrash(ctx, it.DriveWSID, it.ETag); err != nil {
			return err
		}
		item = it
		return nil
	})
	return item, err
}

func (a *App) CalendarList(ctx context.Context, account, tz string) ([]services.CalendarCollection, error) {
	var out []services.CalendarCollection
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewCalendarService(client)
		if err != nil {
			return err
		}
		out, err = svc.ListCalendars(ctx, a.now(), tz)
		return err
	})
	return out, err
}

func (a *App) CalendarAdd(ctx context.Context, account, title, color, tz string) (*services.CalendarCollection, error) {
	var out *services.CalendarCollection
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewCalendarService(client)
		if err != nil {
			return err
		}
		out, err = svc.AddCalendar(ctx, a.now(), tz, title, color)
		return err
	})
	return out, err
}

func (a *App) CalendarRemove(ctx context.Context, account, calQuery, tz string) (*services.CalendarCollection, error) {
	var cal *services.CalendarCollection
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewCalendarService(client)
		if err != nil {
			return err
		}
		c, err := svc.FindCalendar(ctx, a.now(), tz, calQuery)
		if err != nil {
			return err
		}
		if err := svc.RemoveCalendar(ctx, a.now(), tz, c.GUID); err != nil {
			return err
		}
		cal = c
		return nil
	})
	return cal, err
}

func (a *App) CalendarEvents(ctx context.Context, account, fromStr, toStr, tz string) ([]services.CalendarEvent, error) {
	from, to, err := ResolveDateRange(a.now(), fromStr, toStr)
	if err != nil {
		return nil, err
	}
	var out []services.CalendarEvent
	err = a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewCalendarService(client)
		if err != nil {
			return err
		}
		out, err = svc.ListEvents(ctx, from, to, tz)
		return err
	})
	return out, err
}

func (a *App) CalendarGetEvent(ctx context.Context, account, calQuery, eventGUID, tz string) (*services.CalendarEvent, error) {
	var out *services.CalendarEvent
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewCalendarService(client)
		if err != nil {
			return err
		}
		cal, err := svc.FindCalendar(ctx, a.now(), tz, calQuery)
		if err != nil {
			return err
		}
		out, err = svc.GetEventDetail(ctx, cal.GUID, eventGUID, tz)
		return err
	})
	return out, err
}

func (a *App) CalendarAddEvent(ctx context.Context, account string, in services.CalendarEventInput) (*services.CalendarEvent, error) {
	var out *services.CalendarEvent
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewCalendarService(client)
		if err != nil {
			return err
		}
		out, err = svc.AddEvent(ctx, a.now(), in)
		return err
	})
	return out, err
}

func (a *App) CalendarDeleteEvent(ctx context.Context, account, calQuery, eventGUID, tz string) error {
	return a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewCalendarService(client)
		if err != nil {
			return err
		}
		return svc.RemoveEvent(ctx, a.now(), calQuery, eventGUID, tz)
	})
}

// ResolveDateRange parses optional YYYY-MM-DD bounds, defaulting to the full anchor month.
func ResolveDateRange(now time.Time, fromStr, toStr string) (time.Time, time.Time, error) {
	var from, to time.Time
	var hasFrom, hasTo bool
	if fromStr != "" {
		t, err := time.Parse("2006-01-02", fromStr)
		if err != nil {
			return time.Time{}, time.Time{}, apperr.Usage("invalid_date", fmt.Sprintf("invalid --from date %q (expected YYYY-MM-DD)", fromStr))
		}
		from, hasFrom = t, true
	}
	if toStr != "" {
		t, err := time.Parse("2006-01-02", toStr)
		if err != nil {
			return time.Time{}, time.Time{}, apperr.Usage("invalid_date", fmt.Sprintf("invalid --to date %q (expected YYYY-MM-DD)", toStr))
		}
		to, hasTo = t, true
	}
	if hasFrom && hasTo {
		if to.Before(from) {
			return time.Time{}, time.Time{}, apperr.Usage("invalid_date_range", "--to must not be before --from")
		}
		return from, to, nil
	}
	anchor := now
	if hasFrom {
		anchor = from
	} else if hasTo {
		anchor = to
	}
	first := time.Date(anchor.Year(), anchor.Month(), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1)
	return first, last, nil
}

func (a *App) ContactsList(ctx context.Context, account string) ([]services.Contact, error) {
	var out []services.Contact
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewContactsService(client)
		if err != nil {
			return err
		}
		out, err = svc.List(ctx)
		return err
	})
	return out, err
}

func (a *App) ContactsSearch(ctx context.Context, account, query string) ([]services.Contact, error) {
	var out []services.Contact
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewContactsService(client)
		if err != nil {
			return err
		}
		out, err = svc.Search(ctx, query)
		return err
	})
	return out, err
}

func (a *App) ContactsMe(ctx context.Context, account string) (map[string]any, error) {
	var out map[string]any
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewContactsService(client)
		if err != nil {
			return err
		}
		out, err = svc.MeCard(ctx)
		return err
	})
	return out, err
}

func (a *App) PhotosAlbums(ctx context.Context, account string, limit int) ([]services.PhotoAlbum, error) {
	var out []services.PhotoAlbum
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewPhotosService(client)
		if err != nil {
			return err
		}
		out, err = svc.ListAlbums(ctx, limit)
		return err
	})
	return out, err
}

func (a *App) PhotosCount(ctx context.Context, account, smartAlbum string) (int64, error) {
	var count int64
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewPhotosService(client)
		if err != nil {
			return err
		}
		count, err = svc.Count(ctx, smartAlbum)
		return err
	})
	return count, err
}

func (a *App) PhotosList(ctx context.Context, account string, opts services.PhotoListOptions) ([]services.PhotoAsset, error) {
	var out []services.PhotoAsset
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewPhotosService(client)
		if err != nil {
			return err
		}
		out, err = svc.ListAssets(ctx, opts)
		return err
	})
	return out, err
}

func (a *App) NotesFolders(ctx context.Context, account string, limit int) ([]services.NoteFolder, error) {
	var out []services.NoteFolder
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewNotesService(client)
		if err != nil {
			return err
		}
		out, err = svc.Folders(ctx, limit)
		return err
	})
	return out, err
}

func (a *App) NotesList(ctx context.Context, account, folder string, limit int) ([]services.NoteSummary, error) {
	var out []services.NoteSummary
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewNotesService(client)
		if err != nil {
			return err
		}
		out, err = svc.Notes(ctx, folder, limit)
		return err
	})
	return out, err
}

func (a *App) NotesGet(ctx context.Context, account, id string) (*services.NoteDetail, error) {
	var out *services.NoteDetail
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewNotesService(client)
		if err != nil {
			return err
		}
		out, err = svc.GetNote(ctx, id)
		return err
	})
	return out, err
}

func (a *App) RemindersLists(ctx context.Context, account string, limit int) ([]services.ReminderList, error) {
	var out []services.ReminderList
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewRemindersService(client)
		if err != nil {
			return err
		}
		out, err = svc.Lists(ctx, limit)
		return err
	})
	return out, err
}

func (a *App) RemindersList(ctx context.Context, account string, opts services.ReminderListOptions) ([]services.ReminderItem, error) {
	var out []services.ReminderItem
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewRemindersService(client)
		if err != nil {
			return err
		}
		out, err = svc.Reminders(ctx, opts)
		return err
	})
	return out, err
}

func (a *App) RemindersAdd(ctx context.Context, account string, in services.ReminderAddInput) (*services.ReminderItem, error) {
	var out *services.ReminderItem
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewRemindersService(client)
		if err != nil {
			return err
		}
		out, err = svc.AddReminder(ctx, in)
		return err
	})
	return out, err
}

func (a *App) RemindersComplete(ctx context.Context, account, id string, completed bool) (*services.ReminderItem, error) {
	var out *services.ReminderItem
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewRemindersService(client)
		if err != nil {
			return err
		}
		out, err = svc.CompleteReminder(ctx, id, completed)
		return err
	})
	return out, err
}

func (a *App) RemindersDelete(ctx context.Context, account, id string) error {
	return a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewRemindersService(client)
		if err != nil {
			return err
		}
		return svc.DeleteReminder(ctx, id)
	})
}

func (a *App) HMEList(ctx context.Context, account string) ([]services.HideMyEmailAlias, error) {
	var out []services.HideMyEmailAlias
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewHideMyEmailService(client)
		if err != nil {
			return err
		}
		out, err = svc.List(ctx)
		return err
	})
	return out, err
}

func (a *App) InvitesList(ctx context.Context, account string) ([]services.InviteSummary, error) {
	var out []services.InviteSummary
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewInvitesService(client)
		if err != nil {
			return err
		}
		out, err = svc.List(ctx)
		return err
	})
	return out, err
}

func (a *App) MailFolders(ctx context.Context, account string) ([]services.MailFolder, error) {
	var out []services.MailFolder
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewMailService(client)
		if err != nil {
			return err
		}
		out, err = svc.Folders(ctx)
		return err
	})
	return out, err
}

func (a *App) MailList(ctx context.Context, account, folder string, limit int) ([]services.MailMessage, error) {
	var out []services.MailMessage
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewMailService(client)
		if err != nil {
			return err
		}
		out, err = svc.ListMessages(ctx, folder, limit)
		return err
	})
	return out, err
}

func (a *App) MailGet(ctx context.Context, account, folder, id string) (*services.MailMessageDetail, error) {
	var out *services.MailMessageDetail
	err := a.withSession(ctx, account, func(client *auth.Client) error {
		svc, err := services.NewMailService(client)
		if err != nil {
			return err
		}
		out, err = svc.GetMessage(ctx, folder, id)
		return err
	})
	return out, err
}
