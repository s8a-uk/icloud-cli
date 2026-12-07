package commands

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/services"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newPhotosCommand() *cli.Command {
	return &cli.Command{
		Name:    "photos",
		Summary: "Browse iCloud Photos albums and assets via CloudKit",
		Subcommands: []*cli.Command{
			newPhotosCountCommand(),
			newPhotosAlbumsCommand(),
			newPhotosListCommand(),
			newPhotosDownloadCommand(),
		},
	}
}

func newPhotosCountCommand() *cli.Command {
	return &cli.Command{
		Name:    "count",
		Summary: "Return total number of assets in the iCloud Photos library or a smart album",
		Flags: []cli.Flag{
			{Name: "smart-album", Type: cli.FlagString, Description: "Optional smart album (favorites, videos, screenshots, live, panoramas, slomo, timelapse, hidden, deleted)"},
		},
		Fields: []string{"account", "smart_album", "count"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			smart := inv.String("smart-album")
			count, err := svc.PhotosCount(ctx, account, smart)
			if err != nil {
				return nil, err
			}
			out := map[string]any{
				"account": account,
				"count":   count,
			}
			if smart != "" {
				out["smart_album"] = smart
			}
			return &output.Result{Data: out, Columns: inv.Command.Fields}, nil
		},
	}
}

func newPhotosAlbumsCommand() *cli.Command {
	return &cli.Command{
		Name:    "albums",
		Summary: "List iCloud Photos albums",
		Flags: []cli.Flag{
			{Name: "limit", Type: cli.FlagString, Default: "50", Description: "Maximum number of albums to return"},
		},
		Fields: []string{"id", "name", "album_type"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			limit, err := strconv.Atoi(inv.String("limit"))
			if err != nil || limit <= 0 {
				return nil, apperr.Usage("invalid_limit", "--limit must be a positive integer")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			albums, err := svc.PhotosAlbums(ctx, account, limit)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: albums, Columns: inv.Command.Fields}, nil
		},
	}
}

func newPhotosListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Summary: "List iCloud Photos assets",
		Flags: []cli.Flag{
			{Name: "limit", Type: cli.FlagString, Default: "50", Description: "Maximum number of assets to return"},
			{Name: "offset", Type: cli.FlagString, Default: "0", Description: "0-based starting rank for pagination"},
			{Name: "smart-album", Type: cli.FlagString, Description: "Filter by smart album (favorites, videos, screenshots, live, panoramas, slomo, timelapse, hidden, deleted)"},
			{Name: "album", Type: cli.FlagString, Description: "Filter by custom album ID"},
		},
		Fields: []string{"id", "filename", "asset_date", "is_favorite", "item_type", "width", "height", "size", "duration"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			limit, err := strconv.Atoi(inv.String("limit"))
			if err != nil || limit <= 0 {
				return nil, apperr.Usage("invalid_limit", "--limit must be a positive integer")
			}
			offset, err := strconv.Atoi(inv.String("offset"))
			if err != nil || offset < 0 {
				return nil, apperr.Usage("invalid_offset", "--offset must be a non-negative integer")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			assets, err := svc.PhotosList(ctx, account, services.PhotoListOptions{
				Limit:      limit,
				Offset:     offset,
				SmartAlbum: inv.String("smart-album"),
				AlbumID:    inv.String("album"),
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: assets, Columns: inv.Command.Fields}, nil
		},
	}
}

func newPhotosDownloadCommand() *cli.Command {
	return &cli.Command{
		Name:    "download",
		Summary: "Download an iCloud Photos asset by record ID",
		Args: []cli.Arg{
			{Name: "id", Required: true, Description: "Photo asset record ID"},
		},
		Flags: []cli.Flag{
			{Name: "out", Short: "o", Type: cli.FlagString, Description: "Destination file path (default: asset filename in current directory)"},
			{Name: "force", Type: cli.FlagBool, Description: "Overwrite the output file if it already exists"},
		},
		Fields: []string{"id", "out", "bytes"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			id := inv.Args[0]
			outPath := inv.String("out")
			var written int64

			err := withSessionLock(ctx, inv, func(client *auth.Client) error {
				svc, err := services.NewPhotosService(client)
				if err != nil {
					return err
				}
				var resolvedName string
				tmpDir := "."
				if outPath != "" {
					if err := checkOverwrite(outPath, inv.Bool("force")); err != nil {
						return err
					}
					tmpDir = filepath.Dir(outPath)
				}
				tmp, err := os.CreateTemp(tmpDir, ".icloud-dl-*.tmp")
				if err != nil {
					return apperr.Internal(err)
				}
				tmpName := tmp.Name()
				cleanup := true
				defer func() {
					if cleanup {
						_ = os.Remove(tmpName)
					}
				}()

				resolvedName, written, err = svc.DownloadAsset(ctx, id, tmp)
				if err != nil {
					_ = tmp.Close()
					return err
				}
				if err := tmp.Close(); err != nil {
					return apperr.Internal(err)
				}
				if outPath == "" {
					outPath = filepath.Base(resolvedName)
					if err := checkOverwrite(outPath, inv.Bool("force")); err != nil {
						return err
					}
				}
				if err := os.Rename(tmpName, outPath); err != nil {
					return apperr.Internal(err)
				}
				cleanup = false
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"id":    id,
					"out":   outPath,
					"bytes": written,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}
