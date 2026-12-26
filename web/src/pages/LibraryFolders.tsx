import { useEffect, useLayoutEffect, useRef } from "react";
import { ChevronRight } from "lucide-react";
import { useLocation, useNavigationType } from "react-router";

import { catalogItemFromV2 } from "@/api/v2/catalog";
import { isNotFoundProblem } from "@/api/v2/request";
import type { components } from "@/api/v2/schema";
import FolderCard from "@/components/FolderCard";
import ItemCard from "@/components/ItemCard";
import LibraryEmptyState from "@/components/LibraryEmptyState";
import { LoadMoreOnScroll } from "@/components/LoadMoreOnScroll";
import PageUnavailable from "@/components/PageUnavailable";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import ViewTransitionLink from "@/components/ViewTransitionLink";
import { useLibraryFolder } from "@/hooks/queries/libraryFolders";
import { useOverlayPrefs } from "@/hooks/useOverlayPrefs";
import { useUICustomization } from "@/hooks/useUICustomization";
import { useViewTransitionNavigate } from "@/hooks/useViewTransition";
import { numberText, useT } from "@/i18n";
import { extraKindLabel } from "@/lib/extraKinds";
import { formatClock } from "@/lib/markers";
import { buildItemHref } from "@/lib/mediaNavigation";
import { cardGridClasses } from "@/lib/uiCustomization";
import { useWatchPlaybackController } from "@/playback/watchPlaybackContext";
import type { WatchPlaybackStartInput } from "./watchRouteHelpers";

type FolderEntry = components["schemas"]["CatalogFolderEntry"];

function folderHref(libraryId: number, folderId?: string): string {
  return `/library/${libraryId}?tab=folders${folderId ? `&folder=${encodeURIComponent(folderId)}` : ""}`;
}

function clock(seconds?: number): string | undefined {
  return seconds ? numberText(formatClock(seconds)) : undefined;
}

const KNOWN_KINDS = ["folder", "title", "file", "extra"];

function entryKey({ kind, folder, item, file, extra }: FolderEntry): string {
  return `${kind}:${folder?.id ?? item?.content_id ?? file?.file_id ?? extra?.content_id}`;
}

/** The Folders tab: one level of the library's folders (the top one without a folderId), then its videos. */
export default function LibraryFolders({
  libraryId,
  libraryName,
  folderId,
}: {
  libraryId: number;
  libraryName: string;
  folderId?: string;
}) {
  const t = useT();
  const navigate = useViewTransitionNavigate();
  const navigationType = useNavigationType();
  const { cardPresentation } = useUICustomization();
  const gridClasses = cardGridClasses(cardPresentation.poster_size);
  const query = useLibraryFolder(libraryId, folderId);
  const pages = query.data?.pages.map((page) => page.listing);
  const entries = pages?.flatMap((page) => page.items) ?? [];

  // Every level has the same pathname, which leaves the scroll alone; a level
  // just opened starts at its top, and Back returns to where it was left.
  const shownFolder = useRef(folderId);
  useLayoutEffect(() => {
    if (shownFolder.current === folderId) return;
    shownFolder.current = folderId;
    if (navigationType !== "POP") window.scrollTo(0, 0);
  }, [folderId, navigationType]);

  // A folder that holds one title and nothing else gives way to the title's
  // page, so Back returns to the parent folder.
  const onlyTitle =
    folderId && entries.length === 1 && !query.hasNextPage && entries[0]?.kind === "title"
      ? entries[0].item?.content_id
      : undefined;
  useEffect(() => {
    if (onlyTitle) navigate(buildItemHref({ contentId: onlyTitle, libraryId }), { replace: true });
  }, [libraryId, navigate, onlyTitle]);

  if (query.isError && !pages) {
    const missing = isNotFoundProblem(query.error);
    return (
      <PageUnavailable
        title={t(missing ? "web.library.folders.unavailable" : "web.library.browse.loadFailed")}
        onRetry={missing ? undefined : () => void query.refetch()}
        retrying={query.isFetching}
      >
        {folderId ? (
          <Button asChild variant="outline">
            <ViewTransitionLink to={folderHref(libraryId)} up>
              {t("web.library.header.foldersTab")}
            </ViewTransitionLink>
          </Button>
        ) : null}
      </PageUnavailable>
    );
  }

  if (!pages || onlyTitle) {
    return (
      <div className={gridClasses}>
        {Array.from({ length: 24 }, (_, i) => (
          <div key={i}>
            <Skeleton className="aspect-[2/3] rounded-lg" />
            <Skeleton className="mt-2 h-4 w-3/4" />
          </div>
        ))}
      </div>
    );
  }

  const { folder, parents = [] } = pages[0]!;
  return (
    <div className="space-y-5">
      {folder ? (
        <nav
          aria-label={t("web.library.folders.trail")}
          className="text-muted-foreground flex flex-wrap items-center gap-x-1.5 gap-y-1 text-sm"
        >
          <Crumb to={folderHref(libraryId)}>{libraryName}</Crumb>
          {[...parents, folder].map(({ id, name }) => (
            <span key={id} className="flex min-w-0 items-center gap-1.5">
              <ChevronRight aria-hidden="true" className="size-3.5 shrink-0" />
              <Crumb to={id === folder.id ? undefined : folderHref(libraryId, id)}>{name}</Crumb>
            </span>
          ))}
        </nav>
      ) : null}
      {entries.length === 0 ? (
        <LibraryEmptyState libraryId={libraryId} />
      ) : (
        <ul role="list" className={gridClasses}>
          {entries
            .filter((entry) => KNOWN_KINDS.includes(entry.kind))
            .map((entry) => (
              <li key={entryKey(entry)}>
                <FolderEntryTile entry={entry} libraryId={libraryId} />
              </li>
            ))}
        </ul>
      )}
      <LoadMoreOnScroll
        hasNextPage={query.hasNextPage}
        isFetchingNextPage={query.isFetchingNextPage}
        isError={query.isFetchNextPageError}
        onLoadMore={() => void query.fetchNextPage()}
        errorMessage={t("web.library.browse.someItemsFailed")}
        showSpinner
      />
    </div>
  );
}

/** One name of the trail: a link, or the open folder. Names can be in either script. */
function Crumb({ to, children }: { to?: string; children: string }) {
  const name = <bdi>{children}</bdi>;
  return to ? (
    <ViewTransitionLink to={to} up className="hover:text-foreground min-w-0 wrap-anywhere">
      {name}
    </ViewTransitionLink>
  ) : (
    <span aria-current="page" className="text-foreground min-w-0 font-medium wrap-anywhere">
      {name}
    </span>
  );
}

function FolderEntryTile({ entry, libraryId }: { entry: FolderEntry; libraryId: number }) {
  const t = useT();
  const { pathname, search } = useLocation();
  const { startPlayback } = useWatchPlaybackController();
  const { prefs: overlayPrefs, quickActionMode } = useOverlayPrefs();
  const { kind, folder, item, file, extra, name = "" } = entry;
  const fileCount = folder?.file_count ?? entry.file_count;
  const files = fileCount ? t("web.library.folders.fileCount", { count: fileCount }) : undefined;
  const play = (input: WatchPlaybackStartInput) =>
    startPlayback({ ...input, libraryId, returnHref: pathname + search }, "viewer");

  if (kind === "folder" && folder) {
    return (
      <FolderCard
        name={folder.name}
        detail={files}
        picture={folder.picture_url}
        thumbhash={folder.picture_thumbhash}
        to={folderHref(libraryId, folder.id)}
      />
    );
  }
  if (kind === "title" && item) {
    const card = catalogItemFromV2(item);
    return (
      <>
        <ItemCard
          item={name ? { ...card, title: name } : card}
          wrapTitle={name !== ""}
          libraryId={libraryId}
          overlayPrefs={overlayPrefs}
          quickActionMode={quickActionMode}
        />
        {files && <p className="text-muted-foreground px-1 text-xs">{files}</p>}
      </>
    );
  }
  if (kind === "file" && file) {
    const fileId = Number(file.file_id);
    return (
      <FolderCard
        name={name}
        detail={clock(file.duration_seconds)}
        onPlay={() => play({ contentId: file.content_id, fileId, fileTitle: name })}
      />
    );
  }
  if (kind === "extra" && extra) {
    return (
      <FolderCard
        name={extra.title || extraKindLabel(extra.kind)}
        detail={clock(extra.duration_seconds)}
        picture={extra.still_url}
        thumbhash={extra.still_thumbhash}
        onPlay={() => play({ contentId: extra.content_id })}
      />
    );
  }
  return null;
}
