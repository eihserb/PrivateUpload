import encodeQR from "qr";

const QUIET = 4;

/** Returns the dark squares of a QR code as an SVG path, plus the width including its margin. */
export function qrPath(text: string): { path: string; width: number } {
  const rows = encodeQR(text, "raw", { ecc: "medium", border: QUIET });
  const path = rows.map((row, y) => row.map((dark, x) => (dark ? `M${x} ${y}h1v1h-1z` : "")).join("")).join("");
  return { path, width: rows.length };
}

/** Draws the code in the page. Nothing is sent anywhere. */
export function drawQR(into: HTMLElement, text: string, label: string): void {
  const { path, width } = qrPath(text);
  const make = (name: string, attributes: Record<string, string>) => {
    const node = document.createElementNS("http://www.w3.org/2000/svg", name);
    for (const [k, v] of Object.entries(attributes)) node.setAttribute(k, v);
    return node;
  };
  // Always dark on white, because some scanners cannot read inverted codes.
  const svg = make("svg", { viewBox: `0 0 ${width} ${width}`, role: "img", "aria-label": label, "shape-rendering": "crispEdges" });
  svg.append(make("rect", { width: String(width), height: String(width), fill: "#fff" }), make("path", { d: path, fill: "#000" }));
  into.replaceChildren(svg);
}
