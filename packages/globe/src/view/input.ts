import type { ViewController } from "./controller";

export interface InputHandlers {
  /** A click or tap that was not a drag. */
  onTap(x: number, y: number, pointerType: string): void;
  onDoubleTap(x: number, y: number): void;
  onEscape(): void;
  onReset(): void;
  /** The wheel was used while the globe did not have focus, so the page scrolled instead. */
  onWheelIgnored?(): void;
}

const DRAG_THRESHOLD = 4;
const TAP_MAX_MS = 600;
const DOUBLE_TAP_MS = 320;
const DOUBLE_TAP_DISTANCE = 24;

interface ActivePointer {
  x: number;
  y: number;
  startX: number;
  startY: number;
  downAt: number;
  moved: boolean;
}

/**
 * Pointer, wheel and keyboard input for a view.
 *
 * Scrolling the page stays possible: the wheel only zooms while the view has
 * focus (or with Ctrl/Cmd, which is also how a trackpad pinch arrives), and
 * touch scrolling is governed by `touch-action` in the stylesheet, which
 * allows vertical panning until the view has focus. A tap gives it focus.
 */
export function attachInput(element: HTMLElement, controller: ViewController, handlers: InputHandlers): () => void {
  const pointers = new Map<number, ActivePointer>();
  let lastMoveAt = 0;
  let pinchDistance = 0;
  let lastTapAt = -Infinity;
  let lastTapX = 0;
  let lastTapY = 0;

  const local = (event: { clientX: number; clientY: number }): [number, number] => {
    const rect = element.getBoundingClientRect();
    return [event.clientX - rect.left, event.clientY - rect.top];
  };

  const pinchSpan = (): number => {
    const [a, b] = [...pointers.values()];
    return a && b ? Math.hypot(a.x - b.x, a.y - b.y) : 0;
  };

  const onPointerDown = (event: PointerEvent): void => {
    if (event.pointerType === "mouse" && event.button !== 0) return;
    const [x, y] = local(event);
    pointers.set(event.pointerId, { x, y, startX: x, startY: y, downAt: event.timeStamp, moved: false });
    try {
      element.setPointerCapture(event.pointerId);
    } catch {
      // A synthetic pointer cannot be captured; dragging still works inside the element.
    }
    lastMoveAt = event.timeStamp;
    if (pointers.size === 1) {
      controller.pointerAt(null, 0, 0);
      controller.dragStart(performance.now());
    } else if (pointers.size === 2) {
      pinchDistance = pinchSpan();
    }
  };

  const onPointerMove = (event: PointerEvent): void => {
    const [x, y] = local(event);
    const pointer = pointers.get(event.pointerId);
    if (!pointer) {
      if (event.pointerType === "mouse") controller.pointerAt(x, y, 3);
      return;
    }
    const dx = x - pointer.x;
    const dy = y - pointer.y;
    pointer.x = x;
    pointer.y = y;
    if (!pointer.moved && Math.hypot(x - pointer.startX, y - pointer.startY) > DRAG_THRESHOLD) pointer.moved = true;
    const dt = Math.max(0.001, (event.timeStamp - lastMoveAt) / 1000);
    lastMoveAt = event.timeStamp;

    if (pointers.size >= 2) {
      const span = pinchSpan();
      if (pinchDistance > 0 && span > 0) controller.zoomBy(pinchDistance / span);
      pinchDistance = span;
      for (const other of pointers.values()) other.moved = true;
      return;
    }
    if (pointer.moved) controller.dragBy(dx, dy, dt, performance.now());
  };

  const release = (event: PointerEvent, cancelled: boolean): void => {
    const pointer = pointers.get(event.pointerId);
    if (!pointer) return;
    pointers.delete(event.pointerId);
    if (pointers.size > 0) {
      pinchDistance = 0;
      return;
    }
    controller.dragEnd(performance.now(), event.timeStamp - lastMoveAt);
    if (cancelled || pointer.moved || event.timeStamp - pointer.downAt > TAP_MAX_MS) return;
    const [x, y] = local(event);
    element.focus({ preventScroll: true });
    const isDouble = event.timeStamp - lastTapAt < DOUBLE_TAP_MS && Math.hypot(x - lastTapX, y - lastTapY) < DOUBLE_TAP_DISTANCE;
    lastTapAt = isDouble ? -Infinity : event.timeStamp;
    lastTapX = x;
    lastTapY = y;
    if (isDouble) handlers.onDoubleTap(x, y);
    else handlers.onTap(x, y, event.pointerType);
  };

  const onPointerUp = (event: PointerEvent): void => release(event, false);
  const onPointerCancel = (event: PointerEvent): void => release(event, true);
  const onPointerLeave = (event: PointerEvent): void => {
    if (!pointers.has(event.pointerId)) controller.pointerAt(null, 0, 0);
  };

  const onWheel = (event: WheelEvent): void => {
    const focused = element === document.activeElement || element.contains(document.activeElement);
    if (!focused && !event.ctrlKey && !event.metaKey) {
      handlers.onWheelIgnored?.();
      return;
    }
    event.preventDefault();
    const unit = event.deltaMode === 1 ? 32 : event.deltaMode === 2 ? 400 : 1;
    const delta = Math.max(-240, Math.min(240, event.deltaY * unit));
    controller.zoomBy(Math.exp(delta * (event.ctrlKey ? 0.008 : 0.0016)));
  };

  const onKeyDown = (event: KeyboardEvent): void => {
    if (event.target !== element || event.altKey || event.ctrlKey || event.metaKey) return;
    switch (event.key) {
      case "ArrowLeft":
        controller.nudge(-1, 0);
        break;
      case "ArrowRight":
        controller.nudge(1, 0);
        break;
      case "ArrowUp":
        controller.nudge(0, 1);
        break;
      case "ArrowDown":
        controller.nudge(0, -1);
        break;
      case "+":
      case "=":
        controller.zoomBy(0.7);
        break;
      case "-":
      case "_":
        controller.zoomBy(1 / 0.7);
        break;
      case "Home":
      case "0":
        handlers.onReset();
        break;
      case "Escape":
        handlers.onEscape();
        break;
      default:
        return;
    }
    event.preventDefault();
  };

  element.addEventListener("pointerdown", onPointerDown);
  element.addEventListener("pointermove", onPointerMove);
  element.addEventListener("pointerup", onPointerUp);
  element.addEventListener("pointercancel", onPointerCancel);
  element.addEventListener("pointerleave", onPointerLeave);
  element.addEventListener("wheel", onWheel, { passive: false });
  element.addEventListener("keydown", onKeyDown);
  return () => {
    element.removeEventListener("pointerdown", onPointerDown);
    element.removeEventListener("pointermove", onPointerMove);
    element.removeEventListener("pointerup", onPointerUp);
    element.removeEventListener("pointercancel", onPointerCancel);
    element.removeEventListener("pointerleave", onPointerLeave);
    element.removeEventListener("wheel", onWheel);
    element.removeEventListener("keydown", onKeyDown);
  };
}
