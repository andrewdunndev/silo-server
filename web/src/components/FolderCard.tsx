import { Folder, Play } from "lucide-react";

import { ClampedText } from "@/components/ClampedText";
import MediaCardArtwork, { MEDIA_CARD_CAPTION_CLASS } from "@/components/MediaCardArtwork";
import ViewTransitionLink from "@/components/ViewTransitionLink";

interface FolderCardProps {
  name: string;
  detail?: string;
  picture?: string;
  thumbhash?: string;
}

/**
 * A tile of the Folders tab for what has no page of its own: a folder, which
 * opens at `to`, or a video, which `onPlay` starts.
 */
export default function FolderCard({
  name,
  detail,
  picture,
  thumbhash,
  ...action
}: FolderCardProps & ({ to: string } | { onPlay: () => void })) {
  const Mark = "to" in action ? Folder : Play;
  const body = (
    <>
      <MediaCardArtwork
        src={picture}
        thumbhash={thumbhash}
        mediaType={"to" in action ? "folder" : "movie"}
        alt=""
        lazy
      >
        <span className="bg-background/60 absolute start-2 bottom-2 rounded-md p-1.5 backdrop-blur-sm">
          <Mark className="size-4" aria-hidden="true" />
        </span>
      </MediaCardArtwork>
      <div className={MEDIA_CARD_CAPTION_CLASS}>
        <ClampedText
          kind="name"
          text={name}
          title={name}
          className="line-clamp-2 text-[0.875rem] font-semibold tracking-tight wrap-anywhere"
        />
        {detail && <p className="text-muted-foreground mt-1 text-xs">{detail}</p>}
      </div>
    </>
  );
  const className = "media-card group/card block w-full text-start";
  return "to" in action ? (
    <ViewTransitionLink to={action.to} className={className}>
      {body}
    </ViewTransitionLink>
  ) : (
    <button type="button" onClick={action.onPlay} className={className}>
      {body}
    </button>
  );
}
