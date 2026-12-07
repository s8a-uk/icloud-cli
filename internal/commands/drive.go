package commands

import (
	"context"
	"os"
	"path/filepath"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/cli"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/services"
	"github.com/s8a-uk/icloud-cli/internal/output"
)

func newDriveCommand() *cli.Command {
	return &cli.Command{
		Name:    "drive",
		Summary: "Browse and manage iCloud Drive files and folders",
		Subcommands: []*cli.Command{
			newDriveLSCommand(),
			newDriveGetCommand(),
			newDriveUploadCommand(),
			newDriveMkdirCommand(),
			newDriveRenameCommand(),
			newDriveMoveCommand(),
			newDriveTrashCommand(),
			newDriveTrashLSCommand(),
			newDriveRecoverCommand(),
			newDriveDeleteForeverCommand(),
		},
	}
}

func newDriveLSCommand() *cli.Command {
	return &cli.Command{
		Name:    "ls",
		Summary: "List items in an iCloud Drive folder",
		Args: []cli.Arg{
			{Name: "path", Required: false, Description: "Folder path in iCloud Drive (default: root)"},
		},
		Fields: []string{"name", "type", "size", "dateModified", "drivewsid"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			target := ""
			if len(inv.Args) > 0 {
				target = inv.Args[0]
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			items, err := svc.DriveList(ctx, account, target)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: items, Columns: inv.Command.Fields}, nil
		},
	}
}

func newDriveGetCommand() *cli.Command {
	return &cli.Command{
		Name:    "get",
		Summary: "Download a file from iCloud Drive",
		Args: []cli.Arg{
			{Name: "path", Required: true, Description: "File path in iCloud Drive"},
		},
		Flags: []cli.Flag{
			{Name: "out", Short: "o", Type: cli.FlagString, Description: "Destination file path (default: item filename in current directory)"},
			{Name: "force", Type: cli.FlagBool, Description: "Overwrite the output file if it already exists"},
		},
		Fields: []string{"path", "out", "bytes", "drivewsid"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			srcPath := inv.Args[0]
			outPath := inv.String("out")
			var written int64
			var item *services.DriveItem

			err := withSessionLock(ctx, inv, func(client *auth.Client) error {
				svc, err := services.NewDriveService(client)
				if err != nil {
					return err
				}
				node, err := svc.ResolvePath(ctx, srcPath)
				if err != nil {
					return err
				}
				item = node
				if outPath == "" {
					outPath = filepath.Base(node.FullName())
				}
				if err := checkOverwrite(outPath, inv.Bool("force")); err != nil {
					return err
				}
				n, err := downloadAtomic(outPath, func(f *os.File) (int64, error) {
					return svc.Download(ctx, node, f)
				})
				if err != nil {
					return err
				}
				written = n
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"path":      srcPath,
					"out":       outPath,
					"bytes":     written,
					"drivewsid": item.DriveWSID,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDriveUploadCommand() *cli.Command {
	return &cli.Command{
		Name:    "upload",
		Summary: "Upload a local file to an iCloud Drive folder",
		Args: []cli.Arg{
			{Name: "local-file", Required: true, Description: "Local file path to upload"},
			{Name: "dest-folder", Required: true, Description: "Destination folder path in iCloud Drive (use / for root)"},
		},
		Flags: []cli.Flag{
			{Name: "name", Type: cli.FlagString, Description: "Override remote filename"},
		},
		Fields: []string{"local_file", "dest_folder", "name", "bytes", "document_id"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			localPath := inv.Args[0]
			destFolder := inv.Args[1]
			f, err := os.Open(localPath)
			if err != nil {
				if os.IsNotExist(err) {
					return nil, apperr.NotFound("local_file_not_found", "local file not found: "+localPath)
				}
				return nil, apperr.Internal(err)
			}
			defer f.Close()
			fi, err := f.Stat()
			if err != nil {
				return nil, apperr.Internal(err)
			}
			if !fi.Mode().IsRegular() {
				return nil, apperr.Usage("not_a_regular_file", "local path is not a regular file: "+localPath)
			}
			remoteName := inv.String("name")
			if remoteName == "" {
				remoteName = filepath.Base(localPath)
			}

			var docID string
			err = withSessionLock(ctx, inv, func(client *auth.Client) error {
				svc, err := services.NewDriveService(client)
				if err != nil {
					return err
				}
				parent, err := svc.ResolvePath(ctx, destFolder)
				if err != nil {
					return err
				}
				res, err := svc.Upload(ctx, parent, remoteName, f, fi.Size())
				if err != nil {
					return err
				}
				docID, _ = res["document_id"].(string)
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"local_file":  localPath,
					"dest_folder": destFolder,
					"name":        remoteName,
					"bytes":       fi.Size(),
					"document_id": docID,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDriveMkdirCommand() *cli.Command {
	return &cli.Command{
		Name:    "mkdir",
		Summary: "Create a folder in iCloud Drive",
		Args: []cli.Arg{
			{Name: "parent", Required: true, Description: "Parent folder path (use / for root)"},
			{Name: "name", Required: true, Description: "New folder name"},
		},
		Fields: []string{"parent", "name", "created"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			parentPath := inv.Args[0]
			name := inv.Args[1]
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			if err := svc.DriveMkdir(ctx, account, parentPath, name); err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"parent":  parentPath,
					"name":    name,
					"created": true,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDriveRenameCommand() *cli.Command {
	return &cli.Command{
		Name:    "rename",
		Summary: "Rename a file or folder in iCloud Drive",
		Args: []cli.Arg{
			{Name: "path", Required: true, Description: "Item path in iCloud Drive"},
			{Name: "new-name", Required: true, Description: "New name"},
		},
		Fields: []string{"path", "new_name", "renamed"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			itemPath := inv.Args[0]
			newName := inv.Args[1]
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			if err := svc.DriveRename(ctx, account, itemPath, newName); err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"path":     itemPath,
					"new_name": newName,
					"renamed":  true,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDriveMoveCommand() *cli.Command {
	return &cli.Command{
		Name:    "mv",
		Summary: "Move a file or folder to another folder in iCloud Drive",
		Args: []cli.Arg{
			{Name: "src", Required: true, Description: "Source item path"},
			{Name: "dest-folder", Required: true, Description: "Destination folder path (use / for root)"},
		},
		Fields: []string{"src", "dest_folder", "moved"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			src, dst := inv.Args[0], inv.Args[1]
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			if err := svc.DriveMove(ctx, account, src, dst); err != nil {
				return nil, err
			}
			return &output.Result{
				Data:    map[string]any{"src": src, "dest_folder": dst, "moved": true},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDriveTrashLSCommand() *cli.Command {
	return &cli.Command{
		Name:    "trash-ls",
		Summary: "List items in iCloud Drive Trash",
		Fields:  []string{"name", "type", "size", "dateModified", "drivewsid"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			items, err := svc.DriveTrashList(ctx, account)
			if err != nil {
				return nil, err
			}
			return &output.Result{Data: items, Columns: inv.Command.Fields}, nil
		},
	}
}

func newDriveRecoverCommand() *cli.Command {
	return &cli.Command{
		Name:    "recover",
		Summary: "Restore an item from iCloud Drive Trash by name or drivewsid",
		Args: []cli.Arg{
			{Name: "item", Required: true, Description: "Trash item name or drivewsid"},
		},
		Fields: []string{"name", "drivewsid", "recovered"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			item, err := svc.DriveRecover(ctx, account, inv.Args[0])
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data:    map[string]any{"name": item.FullName(), "drivewsid": item.DriveWSID, "recovered": true},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDriveDeleteForeverCommand() *cli.Command {
	return &cli.Command{
		Name:    "delete-forever",
		Summary: "Permanently delete an item from iCloud Drive Trash (requires --yes)",
		Args: []cli.Arg{
			{Name: "item", Required: true, Description: "Trash item name or drivewsid"},
		},
		Flags: []cli.Flag{
			{Name: "yes", Type: cli.FlagBool, Description: "Confirm permanent deletion"},
		},
		Fields: []string{"name", "drivewsid", "deleted"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			if !inv.Bool("yes") {
				return nil, apperr.Usage("confirmation_required", "permanently deleting a Trash item requires --yes")
			}
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			item, err := svc.DriveDeleteForever(ctx, account, inv.Args[0])
			if err != nil {
				return nil, err
			}
			return &output.Result{
				Data:    map[string]any{"name": item.FullName(), "drivewsid": item.DriveWSID, "deleted": true},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}

func newDriveTrashCommand() *cli.Command {
	return &cli.Command{
		Name:    "trash",
		Summary: "Move a file or folder to iCloud Drive Trash (requires --yes)",
		Args: []cli.Arg{
			{Name: "path", Required: true, Description: "Item path in iCloud Drive"},
		},
		Flags: []cli.Flag{
			{Name: "yes", Type: cli.FlagBool, Description: "Confirm moving item to Trash"},
		},
		Fields: []string{"path", "trashed"},
		Run: func(ctx context.Context, inv *cli.Invocation) (*output.Result, error) {
			if !inv.Bool("yes") {
				return nil, apperr.Usage("confirmation_required", "moving a Drive item to Trash requires --yes")
			}
			itemPath := inv.Args[0]
			svc, account, err := getRuntime(inv).resolveService(inv)
			if err != nil {
				return nil, err
			}
			if err := svc.DriveTrash(ctx, account, itemPath); err != nil {
				return nil, err
			}
			return &output.Result{
				Data: map[string]any{
					"path":    itemPath,
					"trashed": true,
				},
				Columns: inv.Command.Fields,
			}, nil
		},
	}
}
