const apiKey = "sk-live-abcdef1234567890";

function runUserCode(code) {
  // hits: javascript.security.eval
  return eval(code);
}

function renderComment(el, userHtml) {
  // hits: javascript.security.innerhtml-assign
  el.innerHTML = userHtml;
}

function cloneState(state) {
  // hits: javascript.performance.json-deep-clone
  return JSON.parse(JSON.stringify(state));
}

function safeParse(text) {
  // clean: JSON.parse alone is fine
  return JSON.parse(text);
}
