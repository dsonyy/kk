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
// The rows of pull requests shown before the rest folds away, so a session with many of them leaves room for its chat.
const ROWS = 4;
// The pull requests that still need work come first: open, then draft, then the ones that are done.
const ORDER = ["open", "draft", "merged", "closed"];
const rank = (p: PullRequest) => (ORDER.indexOf(p.state) + ORDER.length + 1) % (ORDER.length + 1);

export function PullRequests({ c, onReview }: { c: Conversation; onReview?: (compare: string) => void }) {
  const [all, setAll] = useState(false);
  const [every, setEvery] = useState(false);
  const prs = c.prs ?? [];
  if (!prs.length) return null;
  const works = prs.filter((p) => !p.mention).sort((a, b) => rank(a) - rank(b) || a.number - b.number);
  const rows = every ? works : works.slice(0, ROWS);
  const mentions = prs.filter((p) => p.mention);
  const shown = all ? mentions : mentions.slice(0, SHOWN);
  const comments = onReview && c.reviewable && works.length > 0 && c.review_open > 0;
  return (
    <div class="prs">
      {rows.map((p) => (
        <div key={p.url} class="pr-row">
          <a class="pr" href={p.url} target="_blank" rel="noreferrer" title={tip(p)}>
            <span class="mono">#{p.number}</span>
            {p.title && <span class="name">{p.title}</span>}
            {p.files > 0 && (
              <span class="size" title={`${p.additions} ${p.additions === 1 ? "line" : "lines"} added and ${p.deletions} removed in ${p.files} ${p.files === 1 ? "file" : "files"}`}>
                <span class="add">+{p.additions}</span>
                <span class="del">−{p.deletions}</span>
                <span>{p.files === 1 ? "1 file" : `${p.files} files`}</span>
              </span>
            )}
            {p.state && (
              <span class={`state ${p.state}`}>
                <i class="dot" />
                {p.state}
              </span>
            )}
          </a>
          {onReview && c.reviewable && <Button label="Review" class="small" aria-label={`Review #${p.number}`} title={`See the changes of pull request #${p.number} in the whole project, side by side`} onClick={() => onReview(`pr:${p.number}`)} />}
        </div>
      ))}
      {(works.length > ROWS || comments || mentions.length > 0) && (
        <div class="pr-extras">
          {works.length > ROWS && (
            <Button
              label={every ? "Fewer pull requests" : `${works.length - ROWS} more pull ${works.length - ROWS === 1 ? "request" : "requests"}`}
              class="small"
              aria-expanded={every}
              onClick={() => setEvery(!every)}
            />
          )}
          {comments && <Button label={c.review_open === 1 ? "1 open comment" : `${c.review_open} open comments`} class="small" title="Open the review of this session with its comments" onClick={() => onReview("")} />}
          {mentions.length > 0 && <span class="label">Mentions</span>}
          {shown.map((p) => (
            <a key={p.url} class="pr mention" href={p.url} target="_blank" rel="noreferrer" title={tip(p)}>
              <span class="mono">#{p.number}</span>
            </a>
          ))}
          {mentions.length > SHOWN && <Button label={all ? "Fewer" : `${mentions.length - SHOWN} more`} class="small" onClick={() => setAll(!all)} />}
        </div>
      )}
    </div>
  );
}
