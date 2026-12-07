// SPDX-License-Identifier: AGPL-3.0-only

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { DropdownMenu, type MenuEntry } from "./Menu";

function setup() {
  const onRename = vi.fn();
  const onDelete = vi.fn();
  const items: MenuEntry[] = [
    { id: "open", label: "Open" },
    { id: "rename", label: "Rename", onSelect: onRename },
    { id: "dl", label: "Download", disabled: true },
    { type: "separator" },
    { id: "delete", label: "Delete", danger: true, onSelect: onDelete },
  ];
  render(
    <DropdownMenu
      items={items}
      label="Row actions"
      trigger={(p) => (
        <button type="button" {...p}>
          Actions
        </button>
      )}
    />,
  );
  return {
    onRename,
    onDelete,
    trigger: screen.getByRole("button", { name: "Actions" }),
  };
}

describe("Menu", () => {
  it("opens on click, focuses the first item, and skips disabled items with arrows", async () => {
    const user = userEvent.setup();
    const { trigger } = setup();
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    await user.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("menuitem", { name: "Open" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Rename" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Delete" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Open" })).toHaveFocus(); // wraps
    await user.keyboard("{End}");
    expect(screen.getByRole("menuitem", { name: "Delete" })).toHaveFocus();
    await user.keyboard("{Home}");
    expect(screen.getByRole("menuitem", { name: "Open" })).toHaveFocus();
  });

  it("opens with ArrowUp on the last item, supports typeahead, and selects with Enter", async () => {
    const user = userEvent.setup();
    const { onRename, trigger } = setup();
    trigger.focus();
    await user.keyboard("{ArrowUp}");
    expect(screen.getByRole("menuitem", { name: "Delete" })).toHaveFocus();
    await user.keyboard("r");
    expect(screen.getByRole("menuitem", { name: "Rename" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(onRename).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("closes on Escape and returns focus to the trigger", async () => {
    const user = userEvent.setup();
    const { trigger } = setup();
    await user.click(trigger);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("closes on an outside click and does not run disabled items", async () => {
    const user = userEvent.setup();
    const { trigger, onDelete } = setup();
    await user.click(trigger);
    await user.click(screen.getByRole("menuitem", { name: "Download" }));
    expect(screen.getByRole("menu")).toBeInTheDocument();
    await user.click(document.body);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(onDelete).not.toHaveBeenCalled();
  });
});

describe("Menu portal", () => {
  it("renders outside a clipping container and keeps close and focus behaviour", async () => {
    const user = userEvent.setup();
    render(
      <div data-testid="clip" style={{ overflow: "hidden" }}>
        <DropdownMenu
          items={[{ id: "a", label: "Alpha" }]}
          trigger={(p) => (
            <button type="button" {...p}>
              Actions
            </button>
          )}
        />
      </div>,
    );
    const trigger = screen.getByRole("button", { name: "Actions" });
    await user.click(trigger);
    const menu = screen.getByRole("menu");
    expect(screen.getByTestId("clip")).not.toContainElement(menu);
    expect(menu.parentElement).toBe(document.body);
    expect(menu).toHaveStyle({ position: "fixed" });
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).toBeNull();
    expect(trigger).toHaveFocus();
    await user.click(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();
    await user.click(document.body);
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("does not close when pressing inside the portalled menu", async () => {
    const user = userEvent.setup();
    render(
      <DropdownMenu
        items={[
          { type: "label", label: "Hdr" },
          { id: "a", label: "Alpha" },
        ]}
        trigger={(p) => (
          <button type="button" {...p}>
            Actions
          </button>
        )}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Actions" }));
    await user.pointer({
      keys: "[MouseLeft>]",
      target: screen.getByText("Hdr"),
    });
    expect(screen.getByRole("menu")).toBeInTheDocument();
  });
});
