import { render } from "preact";
import { useLayoutEffect, useRef, useState } from "preact/hooks";
import { Button, Scope } from "./mnemonic";

// Frame puts a table of a message in a figure with the bar of a diagram, keeping the table element itself so that its
// dragged column widths stay.
function Frame({ table, onOpen }: { table: HTMLTableElement; onOpen: () => void }) {
  const slot = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => void slot.current!.append(table), [table]);
  return (
    <Scope>
      <figure class="table-frame" data-scope="table">
        <div ref={slot} />
        <figcaption class="diagram-bar">
          <Button label="Open" class="small" title="Open large" onClick={onOpen} />
        </figcaption>
      </figure>
    </Scope>
  );
}

// mountTables gives every table of a message the bar of a diagram, whose Open shows the table over the page.
export function mountTables(box: HTMLElement) {
  const tables = [...box.querySelectorAll("table")];
  const copies = () =>
    tables.map((t) => {
      const copy = t.cloneNode(true) as HTMLTableElement;
      copy.querySelectorAll(".col-resize").forEach((h) => h.remove());
      return copy.outerHTML;
    });
  tables.forEach((table, i) => {
    const host = document.createElement("div");
    host.className = "table-host";
    table.replaceWith(host);
    render(<Frame table={table} onOpen={() => openTables(copies(), i)} />, host);
  });
}

function openTables(list: string[], at: number) {
  const host = document.body.appendChild(document.createElement("div"));
  render(<Viewer list={list} first={at} onClose={() => (render(null, host), host.remove())} />, host);
}

// Viewer shows a table over the page like the diagram viewer. The table scrolls both ways under its header.
function Viewer({ list, first, onClose }: { list: string[]; first: number; onClose: () => void }) {
  const [at, setAt] = useState(first);
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => dialog.current!.showModal(), []);
  const step = (by: number) => setAt((at + by + list.length) % list.length);
  const keys: Record<string, () => void> = list.length > 1 ? { ArrowLeft: () => step(-1), ArrowRight: () => step(1) } : {};
  return (
    <dialog
      ref={dialog}
      class="overlay viewer table-viewer"
      aria-label="Table"
      onClose={onClose}
      onClick={(e) => e.target === e.currentTarget && e.currentTarget.close()}
      onKeyDown={(e) => keys[e.key]?.()}
    >
      <Scope>
        <div class="viewer-bar">
          {list.length > 1 && (
            <span class="viewer-steps">
              <Button label="Previous" class="small" onClick={() => step(-1)} />
              <span>
                {at + 1} / {list.length}
              </span>
              <Button label="Next" class="small" onClick={() => step(1)} />
            </span>
          )}
          <Button label="Close" icon="close" autofocus onClick={() => dialog.current!.close()} />
        </div>
        <div key={at} class="md table-scroll" dangerouslySetInnerHTML={{ __html: list[at] }} />
      </Scope>
    </dialog>
  );
}
