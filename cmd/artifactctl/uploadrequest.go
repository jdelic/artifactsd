package main

import (
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jdelic/artifactsd/internal/units"
	"github.com/jdelic/artifactsd/pkg/apiclient"
)

// newUploadRequestCmd builds `artifactctl upload-request ...` (design/15 §6).
func (a *app) newUploadRequestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "upload-request",
		Aliases: []string{"ur"},
		Short:   "Create and manage upload request links",
	}
	cmd.AddCommand(
		a.newUploadRequestCreateCmd(),
		a.newUploadRequestListCmd(),
		a.newUploadRequestGetCmd(),
		a.newUploadRequestUpdateCmd(),
		a.newUploadRequestCloseCmd(),
		a.newUploadRequestRevokeCmd(),
		a.newUploadRequestSubmissionsCmd(),
	)
	return cmd
}

func (a *app) newUploadRequestCreateCmd() *cobra.Command {
	var (
		targetFolder         string
		label                string
		description          string
		style                string
		allowUploaderAccess  bool
		singleUse            bool
		useSubmissionFolders bool
		allowOverwrite       bool
		notify               string
		maxFiles             int64
		maxFileSize          string
		expiry               expiryFlags
		vis                  visibilityFlags
		crawlable            bool
		noCrawlable          bool
		index                bool
		noIndex              bool
	)
	cmd := &cobra.Command{
		Use:   "create <collection>",
		Short: "Create an upload request link for a collection",
		Long: `Create an upload request link for a collection.

Files uploaded through the link are PRIVATE unless you pass a visibility flag
(--public, --unlisted, --protected). --allow-uploader-access requires --public
or --unlisted.

--notify emails each listed address when an upload through the link completes,
with links to files that can be opened by URL. The server needs SMTP
configured (ARTIFACTSD_SMTP_HOST, ARTIFACTSD_SMTP_FROM).`,
		Args: exactArgs(1, "<collection>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := a.client()
			if err != nil {
				return err
			}

			req := apiclient.CreateUploadRequestRequest{
				Collection:           args[0],
				TargetFolder:         targetFolder,
				Style:                style,
				AllowUploaderAccess:  allowUploaderAccess,
				SingleUse:            singleUse,
				UseSubmissionFolders: useSubmissionFolders,
				AllowOverwrite:       allowOverwrite,
			}
			// The server validates the addresses.
			req.NotifyEmails = splitEmails(notify)
			if label != "" {
				req.Label = &label
			}
			if description != "" {
				req.Description = &description
			}
			if maxFiles > 0 {
				req.MaxFiles = &maxFiles
			}
			if maxFileSize != "" {
				sz, err := units.ParseByteSize(maxFileSize)
				if err != nil {
					return usagef("invalid --max-file-size %q: %v", maxFileSize, err)
				}
				req.MaxFileSize = &sz
			}
			expiresAt, err := expiry.expiresAt()
			if err != nil {
				return err
			}
			if expiresAt != "" {
				req.ExpiresAt = &expiresAt
			}
			visibility, err := vis.resolve()
			if err != nil {
				return err
			}
			fileMeta, err := buildUploadRequestFileMetadata(visibility, crawlable, noCrawlable, index, noIndex)
			if err != nil {
				return err
			}
			req.FileMetadata = fileMeta

			ur, err := cli.CreateUploadRequest(cmd.Context(), &req)
			if err != nil {
				return err
			}
			return a.renderUploadRequest(ur, "created upload request %s\n")
		},
	}
	f := cmd.Flags()
	f.StringVar(&targetFolder, "target-folder", "", "destination folder path inside the collection")
	f.StringVar(&label, "label", "", labelFlagHelp)
	f.StringVar(&description, "description", "", descriptionFlagHelp)
	f.StringVar(&style, "style", "", styleFlagHelp+" (default modern)")
	f.BoolVar(&allowUploaderAccess, "allow-uploader-access", false, "show file URLs to uploaders (public/unlisted files only)")
	f.BoolVar(&singleUse, "single-use", false, "auto-close the link after the first successful submission")
	f.BoolVar(&useSubmissionFolders, "use-submission-folders", false, "store each submission in a unique subfolder")
	f.BoolVar(&allowOverwrite, "allow-overwrite", false,
		"let the link replace files it uploaded itself (never other files); any holder of the link can then replace another holder's file, so prefer --use-submission-folders for shared links")
	f.StringVar(&notify, "notify", "", notifyFlagHelp)
	f.Int64Var(&maxFiles, "max-files", 0, "maximum total files that may be uploaded (0 = unlimited)")
	f.StringVar(&maxFileSize, "max-file-size", "", "per-file size limit, e.g. 10MB, 500KB")
	expiry.register(f)
	vis.register(f)
	f.BoolVar(&crawlable, "crawlable", false, "mark uploaded files crawlable")
	f.BoolVar(&noCrawlable, "no-crawlable", false, "mark uploaded files non-crawlable")
	f.BoolVar(&index, "index", false, "mark uploaded files indexable")
	f.BoolVar(&noIndex, "no-index", false, "mark uploaded files non-indexable")
	return cmd
}

// Help texts shared by create and update.
const (
	labelFlagHelp = "heading and browser-tab title of the upload page that uploaders see; " +
		"also names the link in lists (default page heading: \"Upload files\")"
	notifyFlagHelp      = "comma-separated email addresses notified when an upload completes (server needs SMTP)"
	descriptionFlagHelp = "text shown below the label on the upload page, e.g. what to upload"
	styleFlagHelp       = "look of the upload page: modern (plain card layout) or retro (the admin UI's terminal look)"
)

// splitEmails splits a --notify value; the server validates the addresses.
func splitEmails(list string) []string {
	emails := []string{}
	for _, e := range strings.Split(list, ",") {
		if e = strings.TrimSpace(e); e != "" {
			emails = append(emails, e)
		}
	}
	return emails
}

func (a *app) newUploadRequestUpdateCmd() *cobra.Command {
	var (
		collection           string
		targetFolder         string
		label                string
		description          string
		style                string
		allowUploaderAccess  bool
		singleUse            bool
		useSubmissionFolders bool
		allowOverwrite       bool
		notify               string
		maxFiles             int64
		maxFileSize          string
		expiry               expiryFlags
		noExpiry             bool
		vis                  visibilityFlags
		crawlable            bool
		noCrawlable          bool
		index                bool
		noIndex              bool
	)
	cmd := &cobra.Command{
		Use:   "update <request-id>",
		Short: "Change the settings of an upload request link",
		Long: `Change the settings of an upload request link. Only the flags you pass
change; everything else keeps its value.

Pass an empty value to clear a text setting (--label "", --notify ""), 0 to lift a limit
(--max-files 0, --max-file-size 0) and --no-expiry to remove the expiry.
Boolean settings take an explicit value to turn them off
(--single-use=false).

The new settings apply to uploads from now on. Files already uploaded stay in
their collection and folder and keep the metadata they were uploaded with.`,
		Args: exactArgs(1, "<request-id>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := a.client()
			if err != nil {
				return err
			}
			f := cmd.Flags()
			var req apiclient.PatchUploadRequestRequest
			if f.Changed("collection") {
				req.Collection = &collection
			}
			if f.Changed("target-folder") {
				req.TargetFolder = &targetFolder
			}
			if f.Changed("label") {
				req.Label = &label
			}
			if f.Changed("description") {
				req.Description = &description
			}
			if f.Changed("style") {
				req.Style = &style
			}
			if f.Changed("allow-uploader-access") {
				req.AllowUploaderAccess = &allowUploaderAccess
			}
			if f.Changed("single-use") {
				req.SingleUse = &singleUse
			}
			if f.Changed("use-submission-folders") {
				req.UseSubmissionFolders = &useSubmissionFolders
			}
			if f.Changed("allow-overwrite") {
				req.AllowOverwrite = &allowOverwrite
			}
			if f.Changed("notify") {
				emails := splitEmails(notify)
				req.NotifyEmails = &emails
			}
			if f.Changed("max-files") {
				req.MaxFiles = &maxFiles
			}
			if f.Changed("max-file-size") {
				var sz int64
				if maxFileSize != "0" {
					if sz, err = units.ParseByteSize(maxFileSize); err != nil {
						return usagef("invalid --max-file-size %q: %v", maxFileSize, err)
					}
				}
				req.MaxFileSize = &sz
			}
			expiresAt, err := expiry.expiresAt()
			if err != nil {
				return err
			}
			switch {
			case noExpiry && expiresAt != "":
				return usagef("--no-expiry cannot be combined with --expires or --expires-in")
			case noExpiry:
				none := ""
				req.ExpiresAt = &none
			case expiresAt != "":
				req.ExpiresAt = &expiresAt
			}

			visibility, err := vis.resolve()
			if err != nil {
				return err
			}
			patch, err := buildUploadRequestFileMetadata(visibility, crawlable, noCrawlable, index, noIndex)
			if err != nil {
				return err
			}
			if patch != nil {
				// The API replaces file_metadata as a whole: merge the flags
				// into the link's current document so other keys stay.
				cur, err := cli.GetUploadRequest(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				if req.FileMetadata, err = mergeJSONObjects(cur.FileMetadata, patch); err != nil {
					return err
				}
			}

			ur, err := cli.PatchUploadRequest(cmd.Context(), args[0], &req)
			if err != nil {
				return err
			}
			return a.renderUploadRequest(ur, "updated upload request %s\n")
		},
	}
	f := cmd.Flags()
	f.StringVar(&collection, "collection", "", "move the link to another collection (new uploads only; existing files stay)")
	f.StringVar(&targetFolder, "target-folder", "", "destination folder path inside the collection (\"\" = collection root)")
	f.StringVar(&label, "label", "", labelFlagHelp)
	f.StringVar(&description, "description", "", descriptionFlagHelp)
	f.StringVar(&style, "style", "", styleFlagHelp)
	f.BoolVar(&allowUploaderAccess, "allow-uploader-access", false, "show file URLs to uploaders (public/unlisted files only)")
	f.BoolVar(&singleUse, "single-use", false, "auto-close the link after the next successful submission")
	f.BoolVar(&useSubmissionFolders, "use-submission-folders", false, "store each submission in a unique subfolder")
	f.BoolVar(&allowOverwrite, "allow-overwrite", false, "let the link replace files it uploaded itself (never other files)")
	f.StringVar(&notify, "notify", "", notifyFlagHelp+"; replaces the list")
	f.Int64Var(&maxFiles, "max-files", 0, "maximum total files that may be uploaded (0 = unlimited)")
	f.StringVar(&maxFileSize, "max-file-size", "", "per-file size limit, e.g. 10MB, 500KB (0 = server limit)")
	expiry.register(f)
	f.BoolVar(&noExpiry, "no-expiry", false, "remove the expiry: the link stays open until closed or revoked")
	vis.register(f)
	f.BoolVar(&crawlable, "crawlable", false, "mark uploaded files crawlable")
	f.BoolVar(&noCrawlable, "no-crawlable", false, "mark uploaded files non-crawlable")
	f.BoolVar(&index, "index", false, "mark uploaded files indexable")
	f.BoolVar(&noIndex, "no-index", false, "mark uploaded files non-indexable")
	return cmd
}

// mergeJSONObjects merges the JSON object patch into base, recursing into
// nested objects; patch wins. Either may be empty.
func mergeJSONObjects(base, patch json.RawMessage) (json.RawMessage, error) {
	var b, p map[string]any
	if len(base) > 0 {
		if err := json.Unmarshal(base, &b); err != nil {
			return nil, err
		}
	}
	if len(patch) > 0 {
		if err := json.Unmarshal(patch, &p); err != nil {
			return nil, err
		}
	}
	return json.Marshal(mergeMaps(b, p))
}

func mergeMaps(base, patch map[string]any) map[string]any {
	if base == nil {
		base = map[string]any{}
	}
	for k, v := range patch {
		pm, pok := v.(map[string]any)
		bm, bok := base[k].(map[string]any)
		if pok && bok {
			base[k] = mergeMaps(bm, pm)
			continue
		}
		base[k] = v
	}
	return base
}

// buildUploadRequestFileMetadata assembles the file_metadata document applied
// to every file uploaded through the request link (design/15 §6), or nil when
// no metadata flag was used.
func buildUploadRequestFileMetadata(visibility string, crawlable, noCrawlable, index, noIndex bool) (json.RawMessage, error) {
	crawl, err := buildCrawlPatch(crawlable, noCrawlable, index, noIndex)
	if err != nil {
		return nil, err
	}
	doc := map[string]any{}
	if visibility != "" {
		doc["access"] = map[string]any{"visibility": visibility}
	}
	if len(crawl) > 0 {
		doc["crawl"] = crawl
	}
	if len(doc) == 0 {
		return nil, nil
	}
	return json.Marshal(doc)
}

func (a *app) newUploadRequestListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all upload request links",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cli, err := a.client()
			if err != nil {
				return err
			}
			page, err := cli.ListUploadRequests(cmd.Context())
			if err != nil {
				return err
			}
			if a.jsonOutput() {
				return a.printJSON(page)
			}
			for i := range page.Items {
				ur := &page.Items[i]
				a.printf("%s\t%s\t%s\t%s\n", ur.RequestID, ur.Collection, ur.Status, ur.URL)
			}
			return nil
		},
	}
}

func (a *app) newUploadRequestGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "show <request-id>",
		Aliases: []string{"get"},
		Short:   "Show an upload request link",
		Args:    exactArgs(1, "<request-id>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := a.client()
			if err != nil {
				return err
			}
			ur, err := cli.GetUploadRequest(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return a.renderUploadRequest(ur, "")
		},
	}
}

func (a *app) newUploadRequestCloseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "close <request-id>",
		Short: "Close an upload request link (stops accepting new uploads)",
		Args:  exactArgs(1, "<request-id>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := a.client()
			if err != nil {
				return err
			}
			status := "closed"
			ur, err := cli.PatchUploadRequest(cmd.Context(), args[0], &apiclient.PatchUploadRequestRequest{
				Status: &status,
			})
			if err != nil {
				return err
			}
			return a.printResult(ur, "closed upload request %s\n", args[0])
		},
	}
}

func (a *app) newUploadRequestRevokeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <request-id>",
		Short: "Revoke an upload request link permanently",
		Args:  exactArgs(1, "<request-id>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := a.client()
			if err != nil {
				return err
			}
			if err := cli.RevokeUploadRequest(cmd.Context(), args[0]); err != nil {
				return err
			}
			return a.printResult(map[string]any{"revoked": args[0]}, "revoked upload request %s\n", args[0])
		},
	}
}

func (a *app) newUploadRequestSubmissionsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "submissions <request-id>",
		Short: "List submissions for an upload request link",
		Args:  exactArgs(1, "<request-id>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cli, err := a.client()
			if err != nil {
				return err
			}
			page, err := cli.ListUploadRequestSubmissions(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if a.jsonOutput() {
				return a.printJSON(page)
			}
			if len(page.Items) == 0 {
				a.printf("no submissions yet\n")
				return nil
			}
			for i := range page.Items {
				sub := &page.Items[i]
				ip := ""
				if sub.ClientIP != nil {
					ip = *sub.ClientIP
				}
				a.printf("%s\tfiles:%d\tbytes:%d\t%s\t%s\n",
					sub.SubmissionID, sub.FileCount, sub.TotalBytes, ip, sub.CreatedAt)
			}
			return nil
		},
	}
}

// renderUploadRequest prints an upload request as JSON or a short text summary.
func (a *app) renderUploadRequest(ur *apiclient.UploadRequest, textMsg string) error {
	if a.jsonOutput() {
		return a.printJSON(ur)
	}
	if textMsg != "" {
		a.printf(textMsg, ur.RequestID)
	}
	a.printf("id:         %s\n", ur.RequestID)
	a.printf("url:        %s\n", ur.URL)
	a.printf("collection: %s\n", ur.Collection)
	a.printf("status:     %s\n", ur.Status)
	if ur.TargetFolder != "" {
		a.printf("folder:     %s\n", ur.TargetFolder)
	}
	if ur.Label != nil {
		a.printf("label:      %s\n", *ur.Label)
	}
	if ur.Description != nil {
		a.printf("description: %s\n", *ur.Description)
	}
	if ur.Style != "" {
		a.printf("style:      %s\n", ur.Style)
	}
	a.printf("single_use: %v\n", ur.SingleUse)
	a.printf("overwrite:  %v\n", ur.AllowOverwrite)
	if len(ur.NotifyEmails) > 0 {
		a.printf("notify:     %s\n", strings.Join(ur.NotifyEmails, ", "))
	}
	a.printf("uploaded:   %d files\n", ur.FilesUploaded)
	if ur.ExpiresAt != nil {
		a.printf("expires:    %s\n", *ur.ExpiresAt)
	}
	return nil
}
