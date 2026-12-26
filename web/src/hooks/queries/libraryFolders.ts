import { useInfiniteQuery } from "@tanstack/react-query";

import { v2 } from "@/api/v2/request";
import { artworkQuery, type ArtworkWidthQuery } from "@/lib/artworkWidths";
import { catalogKeys } from "./keys";

/** One level of a library's folders, a page at a time; no folderId reads the top level. */
export function useLibraryFolder(libraryId: number, folderId?: string) {
  return useInfiniteQuery({
    queryKey: catalogKeys.folders(libraryId, folderId),
    queryFn: async ({ pageParam, signal }) => {
      // A cursor is bound to the artwork widths of the page that issued it.
      const artwork = pageParam.artwork ?? artworkQuery("grid");
      const listing = await v2("GET /api/v2/catalog/folders", {
        query: {
          library_id: String(libraryId),
          folder_id: folderId,
          limit: 60,
          cursor: pageParam.cursor,
          ...artwork,
        },
        signal,
      });
      return { listing, artwork };
    },
    initialPageParam: {} as { cursor?: string; artwork?: ArtworkWidthQuery },
    getNextPageParam: ({ listing, artwork }) =>
      listing.page?.next_cursor ? { cursor: listing.page.next_cursor, artwork } : undefined,
    staleTime: 60_000,
  });
}
