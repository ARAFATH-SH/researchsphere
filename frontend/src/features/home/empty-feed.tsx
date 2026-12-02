import { emptyCard } from "./cards";

// EmptyFeed is what the feed (FR-8.2) says when neither the user nor their connections have
// posted anything they may see.
export function EmptyFeed() {
  return (
    <div className={`${emptyCard} p-4 text-rs-body text-rs-text`}>
      Your feed is empty for now. Posts from you and your connections will appear here.
    </div>
  );
}
