import DOMPurify from "dompurify";

// Messages hold raw HTML, and their text can come from a page an agent read. What they draw may not send a request to
// kk with the user's cookie, on its own or on a click, nor lie over kk's page: no form controls, no pings, no inline
// styles. Task lists keep their checkboxes.
const config = {
  FORBID_TAGS: ["form", "button", "select", "option", "optgroup", "datalist", "textarea", "fieldset", "output"],
  FORBID_ATTR: ["style", "ping", "action", "form", "formaction", "formmethod", "formenctype", "formtarget", "background"],
};

export function sanitize(html: string): string {
  const clean = DOMPurify.sanitize(html, config);
  if (!clean.includes("<input")) return clean;
  const box = document.createElement("template");
  box.innerHTML = clean;
  for (const input of box.content.querySelectorAll("input:not([type=checkbox])")) input.remove();
  return box.innerHTML;
}
