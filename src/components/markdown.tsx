import Markdown from "react-markdown";
import rehypeSanitize from "rehype-sanitize";
import remarkGfm from "remark-gfm";
import { cn } from "@/lib/utils";

// Event descriptions are user-written Markdown. Raw HTML is never rendered (react-markdown
// ignores it by default) and the output is sanitised with GitHub's schema, so a description
// cannot inject scripts, styles or event handlers. Links open in a new tab without referrer
// or opener access.

export function MarkdownView({ source, className }: { source: string; className?: string }) {
  return (
    <div className={cn("markdown", className)}>
      <Markdown
        remarkPlugins={[remarkGfm]}
        rehypePlugins={[rehypeSanitize]}
        components={{
          a: ({ href, children }) => (
            <a href={href} target="_blank" rel="noopener noreferrer nofollow ugc">
              {children}
            </a>
          ),
          // eslint-disable-next-line @next/next/no-img-element
          img: ({ src, alt }) => (typeof src === "string" ? <img src={src} alt={alt ?? ""} loading="lazy" referrerPolicy="no-referrer" /> : null),
        }}
      >
        {source}
      </Markdown>
    </div>
  );
}
