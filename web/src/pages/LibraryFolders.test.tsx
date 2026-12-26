// @vitest-environment jsdom

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createMemoryRouter, RouterProvider } from "react-router";
import { beforeEach, expect, it, vi } from "vitest";

import type { WatchDetail } from "@/api/types";
import LibraryPage from "./LibraryPage";
import {
  buildWatchHref,
  buildWatchPageProps,
  createWatchRouteRequest,
  parseWatchHref,
  watchDetailForRequest,
} from "./watchRouteHelpers";

const mocks = vi.hoisted(() => ({ v2: vi.fn(), startPlayback: vi.fn(), foldersEnabled: true }));

vi.mock("@/api/v2/request", async (original) => ({
  ...(await original<typeof import("@/api/v2/request")>()),
  v2: mocks.v2,
}));
vi.mock("@/playback/watchPlaybackContext", () => ({
  useWatchPlaybackController: () => ({ startPlayback: mocks.startPlayback }),
}));
vi.mock("@/hooks/queries/libraries", () => ({
  useUserLibraries: () => ({
    data: [{ id: 7, name: "Courses", type: "mixed", folders_enabled: mocks.foldersEnabled }],
  }),
}));
vi.mock("@/hooks/queries/libraryPageState", () => ({
  useLibraryPageStatePreference: () => ({ ownerKey: null, preference: { libraries: {} } }),
}));
vi.mock("@/hooks/queries/sections", () => ({ useLibraryLayout: () => undefined }));
vi.mock("@/hooks/queries/shuffles", () => ({ useStartShuffle: () => ({}) }));
vi.mock("@/hooks/useOverlayPrefs", () => ({ useOverlayPrefs: () => ({}) }));
vi.mock("@/components/ItemCard", () => ({
  default: ({ item }: { item: { title: string } }) => <p>{item.title}</p>,
}));
vi.mock("./LibraryRecommended", () => ({ default: () => <p>Recommended rows</p> }));
vi.mock("./LibraryBrowse", () => ({ default: () => null }));
vi.mock("./LibraryCollections", () => ({ default: () => null }));

const folder = { id: "f_a", name: "Joinery", file_count: 3 };
const title = { kind: "title", item: { content_id: "movie-1", type: "movie", title: "Glue Up" } };
const file = {
  kind: "file",
  name: "02 - Setup",
  file: { file_id: "12", content_id: "movie-2", duration_seconds: 62 },
};

/** Serves these entries per folder ID, and opens the library's Folders tab. */
function openFolders(levels: Record<string, object[]>) {
  mocks.v2.mockImplementation((_key: string, { query }: { query: { folder_id?: string } }) =>
    Promise.resolve({
      ...(query.folder_id ? { folder } : {}),
      parents: [],
      items: levels[query.folder_id ?? ""],
    }),
  );
  const router = createMemoryRouter(
    [
      { path: "/library/:libraryId", element: <LibraryPage /> },
      { path: "/item/:id", element: <p>Title page</p> },
    ],
    { initialEntries: ["/library/7?tab=folders"] },
  );
  render(
    <QueryClientProvider client={new QueryClient()}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.foldersEnabled = true;
  vi.stubGlobal("scrollTo", vi.fn());
});

it("replaces a level that holds one title", async () => {
  const router = openFolders({ "": [{ kind: "folder", folder }], f_a: [title] });
  fireEvent.click(await screen.findByRole("link", { name: /Joinery.*3 files/ }));
  await screen.findByText("Title page");
  expect(router.state.location.pathname).toBe("/item/movie-1");
  await act(() => router.navigate(-1));
  expect(router.state.location.search).toBe("?tab=folders");
  expect(await screen.findByRole("link", { name: /Joinery/ })).toBeInTheDocument();
});

it("starts a file tile on that exact file without saving progress", async () => {
  openFolders({ "": [title, file] });
  fireEvent.click(await screen.findByRole("button", { name: /02 - Setup/ }));
  const [input, trigger] = mocks.startPlayback.mock.calls[0]!;
  expect(trigger).toBe("viewer");
  const request = createWatchRouteRequest(input);
  expect(request.returnHref).toBe("/library/7?tab=folders");

  // The title's other lesson was left halfway.
  const detail = {
    content_id: "movie-2",
    type: "movie",
    title: "Workshop",
    versions: [{ file_id: 11 }, { file_id: 12 }],
    subtitles: [],
    user_data: { position_seconds: 40, last_file_id: 11 },
  } as unknown as WatchDetail;
  // A reload has only the address to go by.
  for (const started of [request, parseWatchHref(buildWatchHref(request))!]) {
    const item = watchDetailForRequest(detail, started);
    expect(buildWatchPageProps({ request: started, item })).toMatchObject({
      title: "02 - Setup",
      fileId: 12,
      versions: [{ file_id: 12 }],
      versionPicked: true,
      initialPosition: 0,
      forceInitialPosition: true,
      progressPersistence: "client",
      resumeHints: undefined,
    });
  }
});

it("skips an entry of an unknown kind", async () => {
  openFolders({ "": [{ kind: "playlist", name: "Mix" }, title, file] });
  await screen.findByText("Glue Up");
  const grid = screen.getByRole("button", { name: /02 - Setup/ }).closest("ul")!;
  expect(grid.children).toHaveLength(2);
});

it("shows no tab when the library has folders off", async () => {
  mocks.foldersEnabled = false;
  const router = openFolders({ "": [title] });
  expect(await screen.findByText("Recommended rows")).toBeInTheDocument();
  expect(screen.getAllByRole("tab")).toHaveLength(3);
  expect(screen.queryByRole("tab", { name: "Folders" })).toBeNull();
  await waitFor(() => expect(router.state.location.search).toBe(""));
  expect(mocks.v2).not.toHaveBeenCalled();
});
