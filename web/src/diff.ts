import "monaco-editor/features/register.all";
import "monaco-editor/basic-languages/monaco.contribution";
import * as monaco from "monaco-editor/editor/editor.api";
import EditorWorker from "monaco-editor/editor/editor.worker?worker";

// Monaco computes the differences in a worker. Only the editor's own worker is loaded: no language service runs.
(self as unknown as { MonacoEnvironment: unknown }).MonacoEnvironment = { getWorker: () => new EditorWorker() };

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
      ...Object.fromEntries([1, 2, 3, 4, 5, 6].map((n) => [`editorBracketHighlight.foreground${n}`, color("--text-dim")])),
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

export type Diff = { show: (path: string, before: string, after: string) => void; dispose: () => void };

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
    stickyScroll: { enabled: false },
    lineDecorationsWidth: 18,
    bracketPairColorization: { enabled: false },
    contextmenu: false,
  });
  const drop = () => {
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
    dispose() {
      drop();
      editor.dispose();
    },
  };
}
