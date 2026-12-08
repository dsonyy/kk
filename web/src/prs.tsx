import { useState } from "preact/hooks";
import type { Conversation, PullRequest } from "./api";
import { Button } from "./mnemonic";

// The mentioned pull requests shown before the rest folds away.
const SHOWN = 8;

const tip = (p: PullRequest) => [`${p.repo}#${p.number}`, p.title, p.state].filter(Boolean).join(" · ");

// PullRequests is the row of a session's pull requests in its chat: the ones it works on with title and state, then
// the ones it only mentions by number. Each opens on GitHub.
export function PullRequests({ c }: { c: Conversation }) {
  const [all, setAll] = useState(false);
  const prs = c.prs ?? [];
  if (!prs.length) return null;
  const works = prs.filter((p) => !p.mention);
  const mentions = prs.filter((p) => p.mention);
  const shown = all ? mentions : mentions.slice(0, SHOWN);
  return (
    <div class="prs">
      {works.map((p) => (
        <a key={p.url} class="pr" href={p.url} target="_blank" rel="noreferrer" title={tip(p)}>
          <span class="mono">#{p.number}</span>
          {p.title && <span class="name">{p.title}</span>}
          {p.state && <span class="state">{p.state}</span>}
        </a>
      ))}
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
