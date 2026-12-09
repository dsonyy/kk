import { useState } from "preact/hooks";
import type { Conversation, PullRequest } from "./api";
import { Button } from "./mnemonic";

// The mentioned pull requests shown before the rest folds away.
const SHOWN = 8;

const tip = (p: PullRequest) => [`${p.repo}#${p.number}`, p.title, p.state].filter(Boolean).join(" · ");

// The pull requests a session works on, each of which has a review of its own.
export const reviewed = (c: Conversation) => (c.prs ?? []).filter((p) => !p.mention);

// PullRequests is the row of a session's pull requests in its chat: the ones it works on with title and state, then
// the ones it only mentions by number. Each opens on GitHub, and each one the session works on has a button that opens
// the review of exactly its changes. onReview gets what to compare: a pull request, or nothing for the whole session.
export function PullRequests({ c, onReview }: { c: Conversation; onReview?: (compare: string) => void }) {
  const [all, setAll] = useState(false);
  const prs = c.prs ?? [];
  if (!prs.length) return null;
  const works = prs.filter((p) => !p.mention);
  const mentions = prs.filter((p) => p.mention);
  const shown = all ? mentions : mentions.slice(0, SHOWN);
  return (
    <div class="prs">
      {works.map((p) => (
        <span key={p.url} class="pr-row">
          <a class="pr" href={p.url} target="_blank" rel="noreferrer" title={tip(p)}>
            <span class="mono">#{p.number}</span>
            {p.title && <span class="name">{p.title}</span>}
            {p.state && <span class="state">{p.state}</span>}
          </a>
          {onReview && c.reviewable && <Button label="Review" class="small" aria-label={`Review #${p.number}`} title={`See the changes of pull request #${p.number} in the whole project, side by side`} onClick={() => onReview(`pr:${p.number}`)} />}
        </span>
      ))}
      {onReview && c.reviewable && works.length > 0 && c.review_open > 0 && (
        <Button label={c.review_open === 1 ? "1 open comment" : `${c.review_open} open comments`} class="small" title="Open the review of this session with its comments" onClick={() => onReview("")} />
      )}
      {mentions.length > 0 && <span class="label">Mentions</span>}
      {shown.map((p) => (
        <a key={p.url} class="pr mention" href={p.url} target="_blank" rel="noreferrer" title={tip(p)}>
          <span class="mono">#{p.number}</span>
        </a>
      ))}
      {mentions.length > SHOWN && (
<Button label={all ? "Fewer" : `${mentions.length - SHOWN} more`} class="small" onClick={() => setAll(!all)} />
      )}
    </div>
  );
}
