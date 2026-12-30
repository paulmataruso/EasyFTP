// SPDX-License-Identifier: AGPL-3.0-only

import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type Ref,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { Icon } from "../Icon";
import { cx } from "./cx";

export interface MenuItemDef {
  type?: "item";
  id: string;
  label: string;
  icon?: string;
  /** Right-aligned hint such as a shortcut. */
  hint?: string;
  danger?: boolean;
  disabled?: boolean;
  onSelect?: () => void;
  /** Makes this a submenu: choosing it (or Right arrow) shows these in its place. */
  children?: MenuEntry[];
}
export type MenuEntry =
  | MenuItemDef
  | { type: "separator"; id?: string }
  | { type: "label"; label: string };

export type MenuCloseReason = "escape" | "select" | "tab" | "outside";

export interface MenuProps {
  items: MenuEntry[];
  /** Accessible name. */
  label?: string;
  onClose: (reason: MenuCloseReason) => void;
  /** Which item receives focus on mount. */
  initialFocus?: "first" | "last";
  className?: string;
  style?: CSSProperties;
  id?: string;
  ref?: Ref<HTMLDivElement>;
}

const BACK = "menu-back";
const ITEM_SELECTOR = '[role="menuitem"]:not([aria-disabled="true"])';

/** A menu panel with roving focus, typeahead, Escape and Tab handling. Mount it only while open. */
export function Menu({
  items,
  label,
  onClose,
  initialFocus = "first",
  className,
  style,
  id,
  ref: extRef,
}: MenuProps) {
  const ref = useRef<HTMLDivElement>(null);
  const setRef = useCallback(
    (el: HTMLDivElement | null) => {
      ref.current = el;
      if (typeof extRef === "function") extRef(el);
      else if (extRef)
        (extRef as { current: HTMLDivElement | null }).current = el;
    },
    [extRef],
  );
  const buffer = useRef({ text: "", timer: 0 });
  // The open submenu, by item id.
  const [subId, setSubId] = useState<string | null>(null);
  const sub = items.find(
    (e): e is MenuItemDef => "id" in e && e.id === subId && "children" in e,
  );
  const lastSub = useRef<string | null>(null);

  const focusables = useCallback(
    () =>
      Array.from(
        ref.current?.querySelectorAll<HTMLElement>(ITEM_SELECTOR) ?? [],
      ),
    [],
  );

  useEffect(() => {
    const list = focusables();
    (initialFocus === "last" ? list[list.length - 1] : list[0])?.focus();
  }, [focusables, initialFocus]);

  // Entering a submenu focuses its first choice; leaving it returns to the item that opened it.
  useEffect(() => {
    const from = lastSub.current;
    lastSub.current = subId;
    if (subId) focusables()[1]?.focus();
    else if (from)
      focusables()
        .find((el) => el.dataset.menuId === from)
        ?.focus();
  }, [subId, focusables]);

  useEffect(() => {
    const b = buffer.current;
    return () => window.clearTimeout(b.timer);
  }, []);

  function move(delta: number | "first" | "last") {
    const list = focusables();
    if (list.length === 0) return;
    const cur = list.indexOf(document.activeElement as HTMLElement);
    let next: number;
    if (delta === "first") next = 0;
    else if (delta === "last") next = list.length - 1;
    else
      next =
        cur === -1
          ? delta > 0
            ? 0
            : list.length - 1
          : (cur + delta + list.length) % list.length;
    list[next]?.focus();
  }

  function typeahead(ch: string) {
    const b = buffer.current;
    window.clearTimeout(b.timer);
    b.text += ch.toLowerCase();
    b.timer = window.setTimeout(() => (b.text = ""), 600);
    const list = focusables();
    const cur = list.indexOf(document.activeElement as HTMLElement);
    // A repeated single letter cycles through matches; a longer buffer matches from the current item.
    const cycle =
      b.text.length > 1 && b.text.split("").every((c) => c === b.text[0]);
    const needle = cycle ? b.text[0]! : b.text;
    const order = [
      ...list.slice(cur + (cycle || b.text.length === 1 ? 1 : 0)),
      ...list.slice(0, cur + 1),
    ];
    const hit = order.find((el) =>
      (el.textContent ?? "").trim().toLowerCase().startsWith(needle),
    );
    hit?.focus();
  }

  function onKeyDown(e: ReactKeyboardEvent<HTMLDivElement>) {
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        move(1);
        return;
      case "ArrowUp":
        e.preventDefault();
        move(-1);
        return;
      case "Home":
        e.preventDefault();
        move("first");
        return;
      case "End":
        e.preventDefault();
        move("last");
        return;
      case "Escape":
        e.preventDefault();
        e.stopPropagation();
        if (sub) setSubId(null);
        else onClose("escape");
        return;
      case "ArrowLeft":
        if (sub) {
          e.preventDefault();
          setSubId(null);
        }
        return;
      case "ArrowRight": {
        const id = (document.activeElement as HTMLElement | null)?.dataset
          .menuId;
        const item = items.find((x) => "id" in x && x.id === id);
        if (!sub && item && "children" in item && item.children) {
          e.preventDefault();
          setSubId(id!);
        }
        return;
      }
      case "Tab":
        onClose("tab");
        return;
    }
    if (
      e.key.length === 1 &&
      e.key !== " " &&
      !e.ctrlKey &&
      !e.metaKey &&
      !e.altKey
    )
      typeahead(e.key);
  }

  function select(item: MenuItemDef) {
    if (item.disabled) return;
    if (item.children) return setSubId(item.id);
    if (item.id === BACK) return setSubId(null);
    item.onSelect?.();
    onClose("select");
  }

  return (
    <div
      ref={setRef}
      id={id}
      role="menu"
      aria-label={sub ? sub.label : label}
      className={cx("menu", "popover-anim", className)}
      style={style}
      onKeyDown={onKeyDown}
    >
      {(sub
        ? [
            { id: BACK, label: "Back", icon: "chevron-left" },
            { type: "separator" as const, id: "back-sep" },
            ...sub.children!,
          ]
        : items
      ).map((entry, i) => {
        if (entry.type === "separator")
          return (
            <div
              key={entry.id ?? `sep-${i}`}
              className="menu__sep"
              role="separator"
            />
          );
        if (entry.type === "label")
          return (
            <div key={`label-${i}`} className="menu__label" role="presentation">
              {entry.label}
            </div>
          );
        return (
          <div
            key={entry.id}
            role="menuitem"
            tabIndex={-1}
            data-menu-id={entry.id}
            aria-haspopup={entry.children ? "menu" : undefined}
            aria-disabled={entry.disabled ? true : undefined}
            className={cx("menu__item", entry.danger && "menu__item--danger")}
            onClick={() => select(entry)}
            onKeyDown={(e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                select(entry);
              }
            }}
            onMouseMove={(e) => {
              if (!entry.disabled && document.activeElement !== e.currentTarget)
                e.currentTarget.focus();
            }}
          >
            {entry.icon && <Icon name={entry.icon} />}
            <span>{entry.label}</span>
            {entry.hint && <span className="hint">{entry.hint}</span>}
            {entry.children && (
              <span className="hint">
                <Icon name="chevron-right" />
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}

export interface MenuTriggerProps {
  ref: (el: HTMLElement | null) => void;
  onClick: () => void;
  onKeyDown: (e: ReactKeyboardEvent<HTMLElement>) => void;
  "aria-haspopup": "menu";
  "aria-expanded": boolean;
  "aria-controls": string | undefined;
}

export interface DropdownMenuProps {
  items: MenuEntry[];
  /** Render the trigger; spread the given props onto the element. */
  trigger: (props: MenuTriggerProps, open: boolean) => ReactNode;
  /** Accessible name of the menu. */
  label?: string;
  align?: "start" | "end";
  onOpenChange?: (open: boolean) => void;
}

const GAP = 4;
const MARGIN = 8;

/** Trigger plus Menu. Portalled to document.body with fixed positioning so no ancestor's overflow can clip it; focus returns to the trigger on Escape and select. */
export function DropdownMenu({
  items,
  trigger,
  label,
  align = "start",
  onOpenChange,
}: DropdownMenuProps) {
  const [open, setOpen] = useState<false | "first" | "last">(false);
  const [triggerEl, setTriggerEl] = useState<HTMLElement | null>(null);
  const [pos, setPos] = useState<CSSProperties>({
    position: "fixed",
    top: 0,
    left: 0,
    visibility: "hidden",
  });
  const wrap = useRef<HTMLSpanElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const menuId = useId();

  const setState = useCallback(
    (v: false | "first" | "last") => {
      setOpen(v);
      onOpenChange?.(v !== false);
    },
    [onOpenChange],
  );

  const place = useCallback(() => {
    const t = triggerEl;
    const m = menuRef.current;
    if (!t || !m) return;
    const r = t.getBoundingClientRect();
    const w = m.offsetWidth;
    const h = m.offsetHeight;
    const vw = document.documentElement.clientWidth;
    const vh = document.documentElement.clientHeight;
    let left = align === "end" ? r.right - w : r.left;
    left = Math.max(MARGIN, Math.min(left, vw - w - MARGIN));
    const below = r.bottom + GAP;
    const above = r.top - GAP - h;
    let top = below;
    if (below + h > vh - MARGIN && above >= MARGIN) top = above;
    else if (below + h > vh - MARGIN) top = Math.max(MARGIN, vh - h - MARGIN);
    setPos((p) =>
      p.top === top && p.left === left && p.visibility === "visible"
        ? p
        : { position: "fixed", top, left, visibility: "visible" },
    );
  }, [triggerEl, align]);

  useLayoutEffect(() => {
    if (!open) return;
    place();
    window.addEventListener("resize", place);
    window.addEventListener("scroll", place, true);
    return () => {
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", place, true);
    };
  }, [open, place]);

  useEffect(() => {
    if (!open) return;
    function onDown(e: PointerEvent) {
      const n = e.target as Node;
      if (wrap.current?.contains(n) || menuRef.current?.contains(n)) return;
      setState(false);
    }
    document.addEventListener("pointerdown", onDown);
    return () => document.removeEventListener("pointerdown", onDown);
  }, [open, setState]);

  const props: MenuTriggerProps = {
    ref: setTriggerEl,
    onClick: () => setState(open ? false : "first"),
    onKeyDown: (e) => {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        setState("first");
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        setState("last");
      }
    },
    "aria-haspopup": "menu",
    "aria-expanded": open !== false,
    "aria-controls": open ? menuId : undefined,
  };

  // A modal <dialog> lives in the top layer and makes the rest of the page inert, so a menu opened inside one portals into it.
  const host = (open && triggerEl?.closest("dialog")) || document.body;
  return (
    <span ref={wrap} style={{ display: "inline-flex" }}>
      {trigger(props, open !== false)}
      {open &&
        createPortal(
          <Menu
            id={menuId}
            ref={menuRef}
            items={items}
            label={label}
            initialFocus={open}
            style={{ ...pos, zIndex: 40 }}
            onClose={(reason) => {
              setState(false);
              if (reason === "escape" || reason === "select")
                triggerEl?.focus();
            }}
          />,
          host,
        )}
    </span>
  );
}
