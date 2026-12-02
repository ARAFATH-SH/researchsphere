import { splitLinks } from "@/features/messaging/links";

// linkRel is the rel of every link a user wrote (NFR-8.2): the page it opens gets no handle
// on this one, no referrer, and no ranking credit from us.
export const linkRel = "noopener noreferrer nofollow";

// PostText shows a post's or a comment's text as plain text, keeping its line breaks; only
// http(s) addresses become links, opening in a new tab. Nothing in it is ever treated as HTML
// (NFR-8.2): the parts are React text and plain <a> elements.
export function PostText({ body, className = "" }: { body: string; className?: string }) {
  return (
    <p className={`break-words whitespace-pre-wrap [overflow-wrap:anywhere] ${className}`}>
      {splitLinks(body).map((part, i) =>
        part.href ? (
          <a
            key={i}
            href={part.href}
            target="_blank"
            rel={linkRel}
            className="font-medium text-rs-accent-strong underline hover:text-rs-accent-hover"
          >
            {part.text}
          </a>
        ) : (
          part.text
        ),
      )}
    </p>
  );
}
