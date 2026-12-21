import "monaco-editor/features/register.all";
import "monaco-editor/basic-languages/monaco.contribution";
import * as monaco from "monaco-editor/editor/editor.api";
import * as ts from "monaco-editor/languages/features/typescript/register";
import { jsonDefaults } from "monaco-editor/languages/features/json/register";
import "monaco-editor/languages/features/css/register";
import "monaco-editor/languages/features/html/register";
import EditorWorker from "monaco-editor/editor/editor.worker?worker";
import TsWorker from "monaco-editor/language/typescript/ts.worker?worker";
import JsonWorker from "monaco-editor/language/json/json.worker?worker";
import CssWorker from "monaco-editor/language/css/css.worker?worker";
import HtmlWorker from "monaco-editor/language/html/html.worker?worker";

// Monaco computes the differences in a worker, and the languages it knows in depth (TypeScript and JavaScript, JSON, CSS,
// HTML) each run their service in one of their own: hover, go to definition, outline and syntax errors within a file.
const WORKERS: Record<string, new () => Worker> = {
  typescript: TsWorker,
  javascript: TsWorker,
  json: JsonWorker,
  css: CssWorker,
  scss: CssWorker,
  less: CssWorker,
  html: HtmlWorker,
  handlebars: HtmlWorker,
  razor: HtmlWorker,
};
(self as unknown as { MonacoEnvironment: unknown }).MonacoEnvironment = { getWorker: (_: string, label: string) => new (WORKERS[label] ?? EditorWorker)() };

// A file is read alone, without the rest of its project, so what it imports cannot be checked: only its syntax is.
for (const defaults of [ts.typescriptDefaults, ts.javascriptDefaults]) defaults.setDiagnosticsOptions({ noSemanticValidation: true, noSuggestionDiagnostics: true });
jsonDefaults.setDiagnosticsOptions({ validate: true, allowComments: true, trailingCommas: "ignore" });

// The colors come from the CSS variables of app.css, as six hex digits, which is what Monaco's themes take.
function color(name: string): string {
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return v.length === 4 ? `#${v[1]}${v[1]}${v[2]}${v[2]}${v[3]}${v[3]}` : v;
}

function theme() {
  const token = (name: string) => color(name).slice(1);
  monaco.editor.defineTheme("kk", {
    base: "vs-dark",
    inherit: false,
    rules: [
      { token: "", foreground: token("--text") },
      { token: "comment", foreground: token("--code-comment") },
      { token: "keyword", foreground: token("--code-keyword") },
      { token: "string", foreground: token("--code-string") },
      { token: "number", foreground: token("--code-number") },
      { token: "regexp", foreground: token("--code-string") },
      { token: "type", foreground: token("--code-type") },
      { token: "tag", foreground: token("--code-keyword") },
      { token: "attribute.name", foreground: token("--code-type") },
      { token: "attribute.value", foreground: token("--code-string") },
      { token: "delimiter", foreground: token("--text-dim") },
      { token: "constant", foreground: token("--code-number") },
      { token: "variable", foreground: token("--text") },
      { token: "annotation", foreground: token("--code-type") },
      { token: "metatag", foreground: token("--code-keyword") },
      { token: "key", foreground: token("--code-type") },
    ],
    colors: {
      "editor.background": color("--bg"),
      "editor.foreground": color("--text"),
      "editorLineNumber.foreground": color("--line-strong"),
      "editorLineNumber.activeForeground": color("--text"),
      "editor.lineHighlightBackground": color("--surface"),
      "editor.lineHighlightBorder": color("--surface"),
      "editor.selectionBackground": color("--line-strong"),
      "editor.inactiveSelectionBackground": color("--line"),
      "editorGutter.background": color("--bg"),
      "editorWidget.background": color("--surface"),
      "editorWidget.border": color("--line-strong"),
      "input.background": color("--bg"),
      "input.border": color("--line-strong"),
      focusBorder: color("--line-strong"),
      "editorCursor.foreground": color("--text-strong"),
      ...Object.fromEntries([1, 2, 3, 4, 5, 6].map((n) => [`editorBracketHighlight.foreground${n}`, color(["--code-number", "--code-keyword", "--code-type"][n % 3])])),
      "editorBracketPairGuide.activeBackground1": color("--line-strong"),
      "editorStickyScroll.background": color("--surface"),
      "editorStickyScrollHover.background": color("--surface-2"),
      "editorStickyScroll.border": color("--line"),
      "editorHoverWidget.background": color("--surface"),
      "editorHoverWidget.border": color("--line-strong"),
      "editorHoverWidget.foreground": color("--text"),
      "menu.background": color("--surface"),
      "menu.foreground": color("--text"),
      "menu.selectionBackground": color("--surface-2"),
      "menu.selectionForeground": color("--text-strong"),
      "menu.separatorBackground": color("--line"),
      "menu.border": color("--line-strong"),
      "minimapSlider.background": color("--line"),
      "minimapSlider.hoverBackground": color("--line-strong"),
      "minimapSlider.activeBackground": color("--line-strong"),
      "editorError.foreground": color("--err-text"),
      "editorWarning.foreground": color("--warn-text"),
      "peekView.border": color("--line-strong"),
      "peekViewEditor.background": color("--surface"),
      "peekViewResult.background": color("--surface"),
      "peekViewTitle.background": color("--surface-2"),
      "editor.findMatchBackground": color("--diff-add-word"),
      "editor.findMatchHighlightBackground": color("--line-strong"),
      "editor.wordHighlightBackground": color("--line"),
      "editorBracketMatch.background": color("--line"),
      "editorBracketMatch.border": color("--line-strong"),
      "editorIndentGuide.background1": color("--line"),
      "editorLink.activeForeground": color("--text-strong"),
      "editorOverviewRuler.border": color("--line"),
      "editorWidget.foreground": color("--text"),
      "input.foreground": color("--text"),
      "list.hoverBackground": color("--surface-2"),
      "list.activeSelectionBackground": color("--surface-2"),
      "quickInput.background": color("--surface"),
      "quickInput.foreground": color("--text"),
      "scrollbarSlider.background": color("--line"),
      "scrollbarSlider.hoverBackground": color("--line-strong"),
      "scrollbarSlider.activeBackground": color("--line-strong"),
      "minimap.background": color("--bg"),
      "diffEditor.insertedLineBackground": color("--diff-add-bg"),
      "diffEditor.insertedTextBackground": color("--diff-add-word"),
      "diffEditor.removedLineBackground": color("--diff-del-bg"),
      "diffEditor.removedTextBackground": color("--diff-del-word"),
      "diffEditorGutter.insertedLineBackground": color("--diff-add-bg"),
      "diffEditorGutter.removedLineBackground": color("--diff-del-bg"),
      "diffEditor.diagonalFill": color("--line"),
      "diffEditor.border": color("--line"),
    },
  });
}

export type Side = "old" | "new";
// A zone is room under a line of one side for an element of the page, such as a comment thread.
export type Zone = { key: string; side: Side; line: number; el: HTMLElement };
export type Picked = { side: Side; line: number; end: number; quote: string };
export type Diff = {
  show: (path: string, before: string, after: string) => void;
  // zones replaces the zones of the file that is shown.
  zones: (list: Zone[]) => void;
  // picked is called with the text the user selected on either side, and with nothing once the selection is gone. The
  // element sits at the end of the selection while there is one.
  onPick: (el: HTMLElement, picked: (p?: Picked) => void) => void;
  reveal: (side: Side, line: number) => void;
  // mark frames the lines of the change the user is on, on each side that has lines of it.
  mark: (ranges: { side: Side; line: number; end: number }[]) => void;
  // wrap breaks long lines at the edge of each side instead of scrolling them.
  wrap: (on: boolean) => void;
  // inline shows the two versions in one column, the old lines above the new ones.
  inline: (on: boolean) => void;
  // blanks leaves out the changes that are only spaces at the start or end of a line.
  blanks: (ignore: boolean) => void;
  // state is where the user is in the file shown, and restore brings them back there.
  state: () => unknown;
  restore: (state: unknown) => void;
  dispose: () => void;
};

// mount puts a read-only editor into el that shows two versions of a file side by side, each of them whole.
export function mount(el: HTMLElement): Diff {
  theme();
  const editor = monaco.editor.createDiffEditor(el, {
    theme: "kk",
    readOnly: true,
    originalEditable: false,
    renderSideBySide: true,
    useInlineViewWhenSpaceIsLimited: false,
    hideUnchangedRegions: { enabled: false },
    automaticLayout: true,
    scrollBeyondLastLine: false,
    ignoreTrimWhitespace: false,
    renderOverviewRuler: true,
    fontFamily: getComputedStyle(document.documentElement).getPropertyValue("--font-mono"),
    fontSize: 13,
    roundedSelection: false,
    lineDecorationsWidth: 18,
    // What Monaco brings along is on: the map of the file, the lines of the scope pinned at the top, the menu on a
    // right click, pairs of brackets in colors with their guides, folding, hovers, links and the outline.
    stickyScroll: { enabled: true },
    bracketPairColorization: { enabled: true },
    guides: { indentation: true, bracketPairs: true, highlightActiveIndentation: true },
    matchBrackets: "always",
    contextmenu: true,
    useShadowDOM: false,
    minimap: { enabled: true, renderCharacters: false, showSlider: "always" },
    folding: true,
    showFoldingControls: "mouseover",
    hover: { enabled: "on" },
    links: true,
    colorDecorators: true,
    occurrencesHighlight: "singleFile",
    selectionHighlight: true,
    smoothScrolling: true,
    mouseWheelZoom: true,
    renderLineHighlight: "all",
    renderWhitespace: "selection",
    diffCodeLens: false,
    renderMarginRevertIcon: false,
  });
  const sides = { old: editor.getOriginalEditor(), new: editor.getModifiedEditor() };
  // The zones in place, by what they are. One that stays keeps its element in the page, with the text typed into it.
  const live = new Map<string, () => void>();
  const zones = (list: Zone[]) => {
    const name = (z: Zone) => `${z.side} ${z.key} ${z.line}`;
    const keep = new Set(list.map(name));
    for (const [k, remove] of live) {
      if (keep.has(k)) continue;
      remove();
      live.delete(k);
    }
    for (const z of list) {
      if (live.has(name(z))) continue;
      const ed = sides[z.side];
      // The zone only keeps the lines apart. The element lies over it as a widget, where it takes clicks and typing.
      const room = document.createElement("div");
      const widget = { getId: () => `kk.zone.${z.side}.${z.key}`, getDomNode: () => z.el, getPosition: () => null };
      let id: string | undefined;
      // The element is put where its line ends, counted from the editor itself, each time the view moves: the editor
      // does not always say where a zone is before something else redraws it.
      const place = () => {
        const info = ed.getLayoutInfo();
        z.el.style.position = "absolute";
        z.el.style.left = `${info.contentLeft}px`;
        z.el.style.width = `${Math.max(160, info.contentWidth - info.verticalScrollbarWidth - 16)}px`;
        z.el.style.top = `${(z.line > 0 ? ed.getBottomForLineNumber(z.line) : 0) - ed.getScrollTop()}px`;
      };
      // The zone only keeps the lines apart, and grows and shrinks with its element.
      const zone = { afterLineNumber: z.line, heightInPx: 1, domNode: room };
      const fit = () => {
        ed.changeViewZones((a) => {
          zone.heightInPx = Math.max(1, z.el.offsetHeight);
          if (id) a.layoutZone(id);
          else id = a.addZone(zone);
        });
        place();
      };
      ed.addOverlayWidget(widget);
      fit();
      const grown = new ResizeObserver(fit);
      grown.observe(z.el);
      const moved = [ed.onDidLayoutChange(place), ed.onDidScrollChange(place), ed.onDidContentSizeChange(place)];
      const laid = { dispose: () => moved.forEach((m) => m.dispose()) };
      live.set(name(z), () => {
        grown.disconnect();
        laid.dispose();
        ed.removeOverlayWidget(widget);
        ed.changeViewZones((a) => id && a.removeZone(id));
      });
    }
  };
  let unpick = () => {};
  const marks: Record<Side, string[]> = { old: [], new: [] };
  let settle = { dispose: () => {} };
  // hold puts the view on a place and keeps it there while a file just shown settles: its differences may still be
  // computed, they move its lines, and the editor lines the two sides up a frame later. So the place is put now, after
  // the next frames, and once more when the differences are there. A newer place takes over from an older one.
  const hold = (put: () => void) => {
    settle.dispose();
    let live = true;
    const later = () => requestAnimationFrame(() => requestAnimationFrame(() => live && put()));
    put();
    later();
    const wait = editor.onDidUpdateDiff(() => {
      wait.dispose();
      later();
    });
    const giveUp = setTimeout(() => wait.dispose(), 2000);
    settle = { dispose: () => ((live = false), wait.dispose(), clearTimeout(giveUp)) };
  };
  const drop = () => {
    settle.dispose();
    zones([]);
    unpick();
    const m = editor.getModel();
    editor.setModel(null);
    m?.original.dispose();
    m?.modified.dispose();
  };
  return {
    show(path, before, after) {
      drop();
      // The file's name picks the language of both sides.
      const model = (side: string, text: string) => monaco.editor.createModel(text, undefined, monaco.Uri.from({ scheme: side, path: `/${path}` }));
      editor.setModel({ original: model("before", before), modified: model("after", after) });
    },
    zones,
    onPick(el, picked) {
      let at: monaco.Position | undefined;
      let on: monaco.editor.ICodeEditor | undefined;
      const widget = {
        getId: () => "kk.pick",
        getDomNode: () => el,
        getPosition: () => (at ? { position: at, preference: [monaco.editor.ContentWidgetPositionPreference.ABOVE, monaco.editor.ContentWidgetPositionPreference.BELOW] } : null),
      };
      unpick = () => {
        on?.removeContentWidget(widget);
        on = at = undefined;
        picked();
      };
      for (const side of ["old", "new"] as const) {
        const ed = sides[side];
        ed.onDidChangeCursorSelection(({ selection: s }) => {
          if (s.isEmpty()) return void (on === ed && unpick());
          if (on !== ed) {
            on?.removeContentWidget(widget);
            ed.addContentWidget(widget);
            on = ed;
          }
          at = s.getEndPosition();
          ed.layoutContentWidget(widget);
          // A selection that ends at the start of a line does not take that line in.
          const end = s.endColumn === 1 && s.endLineNumber > s.startLineNumber ? s.endLineNumber - 1 : s.endLineNumber;
          picked({ side, line: s.startLineNumber, end, quote: ed.getModel()?.getValueInRange(s) ?? "" });
        });
      }
    },
    reveal(side, line) {
      hold(() => sides[side].revealLineInCenter(Math.max(1, line)));
    },
    mark(ranges) {
      for (const side of ["old", "new"] as const) {
        const model = sides[side].getModel();
        const lines = ranges.filter((r) => r.side === side).flatMap((r) => {
          const out = [];
          for (let n = r.line; n <= Math.min(r.end, model?.getLineCount() ?? 0); n++) {
            const edge = `${n === r.line ? " review-current-first" : ""}${n === r.end ? " review-current-last" : ""}`;
            out.push({
              range: new monaco.Range(n, 1, n, 1),
              options: { isWholeLine: true, className: `review-current${edge}`, marginClassName: `review-current-margin${edge}`, overviewRuler: { color: color("--text-strong"), position: monaco.editor.OverviewRulerLane.Full }, minimap: { color: color("--text-strong"), position: monaco.editor.MinimapPosition.Gutter } },
            });
          }
          return out;
        });
        marks[side] = sides[side].deltaDecorations(marks[side], lines);
      }
    },
    wrap(on) {
      editor.updateOptions({ diffWordWrap: on ? "on" : "off", wordWrap: on ? "on" : "off" });
    },
    // The place is the first line in view on the new side and how far it is scrolled past, which holds when lines
    // above it change their height.
    inline(on) {
      editor.updateOptions({ renderSideBySide: !on });
    },
    blanks(ignore) {
      editor.updateOptions({ ignoreTrimWhitespace: ignore });
    },
    state() {
      const ed = sides.new;
      const line = ed.getVisibleRanges()[0]?.startLineNumber ?? 1;
      return { line, past: ed.getScrollTop() - ed.getTopForLineNumber(line), left: ed.getScrollLeft() };
    },
    restore(state) {
      const at = state as { line: number; past: number; left: number };
      const put = () => {
        sides.new.setScrollTop(sides.new.getTopForLineNumber(at.line) + at.past);
        sides.new.setScrollLeft(at.left);
      };
      hold(put);
    },
    dispose() {
      drop();
      editor.dispose();
    },
  };
}

// file puts a read-only editor into el that shows one file, with its line framed and in view when one is given.
export function file(el: HTMLElement, path: string, text: string, line?: number): { dispose: () => void } {
  theme();
  const model = monaco.editor.createModel(text, undefined, monaco.Uri.from({ scheme: "file", path: `/${path}` }));
  const editor = monaco.editor.create(el, {
    model,
    theme: "kk",
    readOnly: true,
    automaticLayout: true,
    scrollBeyondLastLine: false,
    fontFamily: getComputedStyle(document.documentElement).getPropertyValue("--font-mono"),
    fontSize: 13,
    roundedSelection: false,
    lineDecorationsWidth: 18,
    stickyScroll: { enabled: true },
    bracketPairColorization: { enabled: true },
    minimap: { enabled: true, renderCharacters: false, showSlider: "always" },
    renderLineHighlight: "none",
  });
  if (line && line <= model.getLineCount()) {
    editor.createDecorationsCollection([
      {
        range: new monaco.Range(line, 1, line, 1),
        options: { isWholeLine: true, className: "review-current review-current-first review-current-last", marginClassName: "review-current-margin review-current-first review-current-last", overviewRuler: { color: color("--text-strong"), position: monaco.editor.OverviewRulerLane.Full } },
      },
    ]);
    editor.revealLineInCenter(line);
  }
  return {
    dispose() {
      editor.dispose();
      model.dispose();
    },
  };
}
