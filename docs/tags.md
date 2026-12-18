# kk tags

kk draws small XML tags with the prefix `kk:` in your messages as widgets in its chat. Write them inside an ordinary Markdown message. A tag kk does not know, or a malformed one, shows as the text you wrote; a tag inside a code block or a code span stays text, so quote tags there when you write about them.

## When to use them

- Ask the user a question or for a decision with a form: they answer with a click instead of typing.
- Report in plain Markdown text. Draw diagrams in Mermaid code blocks, as before.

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
