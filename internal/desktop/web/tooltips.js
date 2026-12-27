// Field captions and profile toolbar icons are hover targets. Controls can expose the same
// description to assistive technology without opening a popup on focus.
function createTooltips(node, language) {
  const root = document.querySelector("#help");
  const topics = new Map();
  let anchor, visible, timer, capturing = false;
  const action = node("div",{role:"tooltip",class:"action-tip",hidden:true});
  root.append(action);

  function describe(key, caption, control = caption) {
    if (!Object.hasOwn(fieldHelp, key)) return caption;
    let tip = topics.get(key);
    if (!tip) {
      tip = node("div", {id:"help-" + key, role:"tooltip", hidden:true});
      root.append(tip);
      topics.set(key, tip);
    }
    update(key);
    caption.setAttribute("data-help", key);
    control.setAttribute("aria-describedby", tip.id);
    return caption;
  }

  function update(key, details = "") {
    const tip = topics.get(key);
    if (!tip) return;
    const text = fieldHelp[key][language()] + details;
    if (tip.textContent === text) return;
    tip.textContent = text;
    if (visible === tip) position(anchor, tip);
  }

  function hide() {
    clearTimeout(timer);
    if (visible) visible.hidden = true;
    visible = anchor = null;
    capturing = false;
  }

  function show(target) {
    if (!target.isConnected || !target.matches(":hover") || !target.getClientRects().length) {
      hide();
      return;
    }
    const tip = target.matches(".tool-icon") ? action : topics.get(target.getAttribute("data-help"));
    if (tip === action) tip.textContent = target.getAttribute("aria-label");
    tip.hidden = false;
    position(target, tip);
    visible = tip;
  }

  function position(target, tip) {
    const rect = target.getBoundingClientRect();
    const margin = 8, gap = 5;
    const {width, height} = tip.getBoundingClientRect();
    const below = rect.bottom + gap, above = rect.top - gap - height;
    const top = above >= margin ? above : below;
    tip.style.top = Math.max(margin, Math.min(top, innerHeight - height - margin)) + "px";
    tip.style.left = Math.max(margin, Math.min(rect.left, innerWidth - width - margin)) + "px";
  }

  const trigger = el => el?.closest?.("[data-help],.tool-icon");
  document.addEventListener("pointerover", e => {
    const target = trigger(e.target);
    if (target === anchor) return;
    hide();
    if (!target || e.pointerType === "touch" || e.buttons) return;
    anchor = target;
    timer = setTimeout(() => show(target), 400);
  });
  document.addEventListener("pointerout", e => {
    if (!anchor || trigger(e.relatedTarget) === anchor) return;
    // The Windows snipping overlay can take focus and capture the mouse
    // without the pointer ever moving away from the caption.
    if (!e.relatedTarget && (capturing || e.metaKey || e.shiftKey)) return;
    hide();
  });
  document.addEventListener("keydown", e => {
    if (e.key === "Meta" || e.metaKey || e.key === "PrintScreen") {
      capturing = !!visible;
      return;
    }
    if (e.key === "Shift" || e.key === "Control" || e.key === "Alt") return;
    if (e.key === "Escape" && visible) {
      e.preventDefault();
      e.stopImmediatePropagation();
    }
    hide();
  }, true);
  // A scroll that reveals a caption may arrive after pointerover. The
  // pending timer checks hover again against the final layout.
  document.addEventListener("scroll", () => { if (visible) hide(); }, true);
  for (const event of ["pointerdown","input","change"])
    document.addEventListener(event, hide, true);
  document.addEventListener("visibilitychange", () => { if (document.hidden && !capturing) hide(); });
  window.addEventListener("focus", () => {
    if (capturing && !anchor.matches(":hover")) hide();
    capturing = false;
  });
  window.addEventListener("resize", hide);
  return {describe, update, hide, beforeReplace(parent) {
    if (anchor && parent.contains(anchor)) hide();
  }};
}
