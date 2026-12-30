import { type ClassValue, clsx } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

// Helpers for deciding whether an outside interaction should close a Sheet or Dialog.
//
// Radix overlays inside a drawer (Select, DropdownMenu, Popover, etc.) are portaled
// outside the drawer. When an overlay is open and the user clicks outside, both the
// Select and Sheet DismissableLayers handle the same pointerdown. Select closes first
// and React flushes that discrete event synchronously, so the overlay's data-state is
// already "closed" when the Sheet handler runs. Checking its current state is therefore
// unreliable, as confirmed in testing.
//
// Instead, Radix listens during the bubbling phase. We record whether an overlay is
// open during capture, before Radix handles pointerdown, then read that value in
// onInteractOutside to decide whether the Sheet or Dialog should close.
function isRadixOverlayOpenNow(): boolean {
  if (typeof document === "undefined") return false;
  return !!document.querySelector(
    [
      "[data-slot='select-trigger'][data-state='open']",
      "[data-slot='select-content'][data-state='open']",
      "[role='listbox'][data-state='open']",
      "[data-radix-popper-content-wrapper]",
      "[aria-expanded='true'][data-state='open']",
    ].join(","),
  );
}

let overlayOpenAtLastPointerDown = false;
if (typeof document !== "undefined") {
  document.addEventListener(
    "pointerdown",
    () => {
      overlayOpenAtLastPointerDown = isRadixOverlayOpenNow();
    },
    true, // Capture before Radix's bubbling-phase pointerdown handlers.
  );
}

// Returns whether a Radix overlay was open at the most recent pointerdown. A click
// outside a Sheet or Dialog closes only the overlay, not its parent.
export function radixOverlayWasOpenAtPointerDown(): boolean {
  return overlayOpenAtLastPointerDown;
}

// Copies text to the clipboard and returns whether the operation succeeded.
// navigator.clipboard is available only in secure contexts (HTTPS / localhost).
// When accessed over HTTP via an IP address, it may be undefined, so fall back to
// document.execCommand("copy").
export async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Continue with the fallback.
    }
  }
  try {
    const textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.style.position = "fixed";
    textarea.style.left = "-9999px";
    textarea.style.top = "0";
    document.body.appendChild(textarea);
    textarea.focus();
    textarea.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(textarea);
    return ok;
  } catch {
    return false;
  }
}

export const getInitials = (str: string): string => {
  if (typeof str !== "string" || !str.trim()) return "?";

  return (
    str
      .trim()
      .split(/\s+/)
      .filter(Boolean)
      .map((word) => word[0])
      .join("")
      .toUpperCase() || "?"
  );
};
