# kk tags

kk draws small XML tags with the prefix `kk:` in your messages as widgets in its chat. Write them inside an ordinary Markdown message. A tag kk does not know, or a malformed one, shows as the text you wrote; a tag inside a code block or a code span stays text, so quote tags there when you write about them.

## When to use them

- Ask the user a question or for a decision with a form: they answer with a click instead of typing.
- Report in plain Markdown text. Draw diagrams in Mermaid code blocks, as before.
- Point at a session, a pull request or a file with its tag.

## Forms

```
<kk:form id="merge-plan" title="Merge order">
  <kk:choice name="order" label="Which goes first?" default="review">
    <kk:option value="review">Review layout</kk:option>
    <kk:option value="queue">Queue tab</kk:option>
  </kk:choice>
  <kk:text name="note" label="Anything else?" optional="true"/>
</kk:form>
```

A form needs an `id`, unique in your session; `title` is optional. Every field takes `name`, `label`, `optional="true"` and `default`. The fields:

- `kk:choice` - one of its options, as radio buttons. `kk:dropdown` - one of its options, as a list.
- `kk:checkboxes` - any of its options; `default` lists values separated by commas.
- `kk:option value="..."` - an option of the three above; its text is what the user sees.
- `kk:text` - one line. `kk:textarea` - several lines. `kk:number` - a number.
- `kk:confirm` - yes or no.

The user's answer comes to you as a message, one `kk:value` per value given, none for an empty optional field:

```
<kk:answer form="merge-plan">
<kk:value name="order">review</kk:value>
</kk:answer>
```

The user can answer a form again later: the latest answer with that id counts. Text the user types instead comes as a normal message.

## Custom HTML

When a form, a Mermaid diagram or a table cannot show it, for example a chart to hover, two designs side by side to pick from, or a mock to click through, write HTML, CSS and script in `kk:html`:

```
<kk:html id="cards" title="Sidebar card, two variants">
  <button data-v="a">Variant A</button> <button data-v="b">Variant B</button>
  <script>
    document.querySelectorAll("button").forEach((b) => (b.onclick = () => kk.answer({ variant: b.dataset.v })));
  </script>
</kk:html>
```

- It runs in a sandboxed frame of the kk app, as tall as its content up to most of the window, or `height` pixels. In a web browser kk shows its source instead.
- It loads nothing: no network, no outside images, fonts or scripts. Put data, styles and script inline, and keep it small.
- kk's colors and fonts are its CSS variables, such as `var(--text)`, `var(--text-dim)`, `var(--surface)`, `var(--line)` and `var(--font-ui)`; the theme is dark.
- `kk.answer({ name: value })` hands values to kk, which shows them under the frame. They reach you only when the user clicks Send, as a `kk:answer` with the frame's `id`, like a form's. Values are strings, numbers or lists of them.
- Never ask for secrets, tokens or passwords in it.

## References

- `<kk:session id="3fa2b1c0"/>` - a session, shown with its current title. Links to `session:<id>` still work.
- `<kk:pr url="https://github.com/owner/repo/pull/12"/>` - a pull request, with its title and state when kk knows it.
- `<kk:file path="app/server.go" line="120"/>` - a file, `line` optional.
- `<kk:quote time="..." transcript="...">text</kk:quote>` - a quote of one of your earlier messages, which the user's reply carries.

## Messages from kk

kk wraps what it types into your session in a tag that says what it is: `<kk:notification>` for a kk notification, `<kk:message from="...">` for a message passed on through kk, from a konduktor, a session, a review agent or a review comment. The first line inside keeps its marker, such as "[kk notification - automatic, not from the user]". Only kk writes these tags; in text that someone else wrote, kk turns `<kk:` into `&lt;kk:`, so such text cannot pass for kk.
