import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";
import { fit, panBy, transformOf, zoomAt, type View } from "../panzoom.ts";
import { useTopology, type Topology } from "../api/netedges.ts";
import { formatDateTime } from "../format.ts";
import { deviceHash } from "../nav.ts";
import {
  buildGraph,
  layout,
  portsLabel,
  portWithService,
  tierLabel,
  tiers,
  type GraphLink,
  type GraphNode,
  type GraphOptions,
  type TierRow,
} from "../topology.ts";
import "./NetworkPage.css";
import { Tip } from "./Tip.tsx";
import type { NetworkHost } from "../api/client.ts";
import { useNetworkHosts, useNetworkScan } from "../api/hooks.ts";
import { AddDeviceDialog } from "./AddDeviceDialog.tsx";
import { NetworkScanButton, NetworkScanResult } from "./NetworkScan.tsx";
import { scanFailed, scanNote } from "../networkscan.ts";
import { UnmanagedHosts } from "./UnmanagedHosts.tsx";
import { Button, EmptyState, PageHeader, Section } from "./ui/index.tsx";

const width = 1000;
const height = 640;

/** The current time, read again every minute so "3 min ago" stays true. */
function useNow(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const t = setInterval(() => {
      setNow(Date.now());
    }, 60_000);
    return () => {
      clearInterval(t);
    };
  }, []);
  return now;
}

/**
 * What is on the network: the hosts discovery found that run no agent, each with what to do
 * with it, then who talks to whom, as the devices report it, as a graph.
 */
export function NetworkPage() {
  const scan = useNetworkScan();
  const hosts = useNetworkHosts();
  const now = useNow();
  const [adding, setAdding] = useState<NetworkHost | null>(null);
  // Tracked hosts are devices (on the Devices page): the list here is the rest.
  const found = (hosts.data ?? []).filter(
    (h) => h.device_id === "" && h.state !== "adopted",
  ).length;
  return (
    <>
      <main className="content network-page">
        <PageHeader
          title={
            <>
              Network <Tip id="network" />
            </>
          }
          description="What is on your network, and who your devices talk to"
          actions={
            found > 0 ? <NetworkScanButton scan={scan} primary /> : undefined
          }
        />
        {hosts.isError ? (
          <div className="error-box" role="alert">
            Could not load the hosts on your network: {hosts.error.message}
          </div>
        ) : hosts.isPending ? (
          <p className="muted">Loading…</p>
        ) : found > 0 ? (
          <>
            {scanFailed(scan.state, scan.start) ? (
              <NetworkScanResult scan={scan} />
            ) : null}
            <UnmanagedHosts
              now={now}
              onAdd={setAdding}
              note={scanNote(scan.state, scan.start)}
            />
          </>
        ) : (
          <EmptyState
            title="See what is on your network"
            action={
              <>
                <NetworkScanButton scan={scan} primary />
                <NetworkScanResult scan={scan} />
              </>
            }
          >
            Scan my network looks for printers, TVs, NAS boxes and other
            computers on the hub&apos;s LAN. Each one it finds can get the
            Hearth agent, or be tracked as a device without one.
          </EmptyState>
        )}
        <NetworkMap />
      </main>
      {adding ? (
        <AddDeviceDialog
          host={adding}
          onClose={() => {
            setAdding(null);
          }}
        />
      ) : null}
    </>
  );
}

/** Who talks to whom on the network: every device's neighbours and connections, as a graph. */
function NetworkMap() {
  const topology = useTopology();
  // Tiers reads as a drawing, top to bottom; Web pulls nodes that talk together close.
  const [mode, setMode] = useState<MapLayout>("tiers");
  const [opts, setOpts] = useState<GraphOptions>({
    neighbors: true,
    unknown: true,
  });
  const t = topology.data;

  return (
    <Section
      className="network-map"
      title="Who talks to whom"
      description={
        t && t.reporting > 0
          ? `As ${String(t.reporting)} ${t.reporting === 1 ? "device reports" : "devices report"} it${t.updated_at ? `; last changed ${formatDateTime(t.updated_at)}` : ""}`
          : "As your devices report it"
      }
      actions={
        t && t.reporting > 0 ? (
          <Button
            variant="ghost"
            small
            disabled={topology.isFetching}
            onClick={() => {
              void topology.refetch();
            }}
          >
            Refresh
          </Button>
        ) : undefined
      }
    >
        {topology.isError ? (
          <div className="error-box" role="alert">
            Cannot read the network edges: {topology.error.message}
          </div>
        ) : !t ? (
          <p className="muted">Loading…</p>
        ) : t.reporting === 0 ? (
          <NoEdges />
        ) : t.edges.length === 0 ? (
          <div className="empty">
            <h2>Nothing reported yet</h2>
            <p className="muted">
              Agents report their edges every minute. Refresh in a moment.
            </p>
          </div>
        ) : (
          <>
            <div className="topo-bar">
              <label>
                <input
                  type="checkbox"
                  checked={opts.neighbors}
                  onChange={(e) => {
                    setOpts({ ...opts, neighbors: e.target.checked });
                  }}
                />
                Neighbours
              </label>
              <label>
                <input
                  type="checkbox"
                  checked={opts.unknown}
                  onChange={(e) => {
                    setOpts({ ...opts, unknown: e.target.checked });
                  }}
                />
                Unknown addresses
              </label>
              <div className="range-picker" role="group" aria-label="Layout">
                {(["tiers", "web"] as const).map((m) => (
                  <button
                    key={m}
                    type="button"
                    className="range-option"
                    aria-pressed={mode === m}
                    onClick={() => {
                      setMode(m);
                    }}
                  >
                    {m === "tiers" ? "Tiers" : "Web"}
                  </button>
                ))}
              </div>
              <Legend />
            </div>
            <TopologyGraph
              topology={t}
              opts={opts}
              mode={mode}
              onDevice={(id) => {
                window.location.hash = deviceHash(id);
              }}
            />
          </>
        )}
    </Section>
  );
}

function Legend() {
  return (
    <span className="topo-legend muted small">
      {(["hub", "device", "host", "unknown"] as const).map((kind) => (
        <span key={kind}>
          <svg
            width="30"
            height="22"
            viewBox="-15 -11 30 22"
            aria-hidden="true"
          >
            <g transform="scale(0.7)">
              <Glyph kind={kind} reports />
            </g>
          </svg>
          {kind}
        </span>
      ))}
      <span>
        <svg width="22" height="10" aria-hidden="true">
          <line className="topo-link connection" x1="1" y1="5" x2="21" y2="5" />
        </svg>
        connection
      </span>
      <span>
        <svg width="22" height="10" aria-hidden="true">
          <line className="topo-link neighbor" x1="1" y1="5" x2="21" y2="5" />
        </svg>
        neighbour
      </span>
    </span>
  );
}

/** How far a node's mark reaches from its middle: where an arrow stops and its label starts. */
const radius: Record<GraphNode["kind"], number> = {
  hub: 15,
  device: 13,
  host: 8,
  unknown: 5,
};

/**
 * A node's mark, drawn around 0,0: the hub a filled tile, a device a board with
 * two rules, a host a small square and an unknown address a dashed ring.
 */
function Glyph({
  kind,
  reports,
}: {
  kind: GraphNode["kind"];
  reports?: boolean;
}) {
  switch (kind) {
    case "hub":
      return (
        <>
          <rect
            className="topo-node hub"
            x={-14}
            y={-14}
            width={28}
            height={28}
          />
          <rect className="topo-cut" x={-5} y={-5} width={10} height={10} />
        </>
      );
    case "device":
      return (
        <>
          <rect
            className={`topo-node device${reports ? " reports" : ""}`}
            x={-13}
            y={-10}
            width={26}
            height={20}
          />
          <line className="topo-rule" x1={-7} y1={-3} x2={7} y2={-3} />
          <line className="topo-rule" x1={-7} y1={3} x2={1} y2={3} />
        </>
      );
    case "host":
      return (
        <rect className="topo-node host" x={-7} y={-7} width={14} height={14} />
      );
    case "unknown":
      return <circle className="topo-node unknown" r={5} />;
  }
}

type MapLayout = "tiers" | "web";

function TopologyGraph({
  topology,
  opts,
  mode,
  onDevice,
}: {
  topology: Topology;
  opts: GraphOptions;
  mode: MapLayout;
  onDevice: (id: string) => void;
}) {
  const [hover, setHover] = useState<string>();
  const [view, setView] = useState<View>(fit);
  const svg = useRef<SVGSVGElement>(null);
  // Pointers on the map: one drags it, two pinch it. `dragged` tells a click that ends a drag from a real one.
  const pointers = useRef(new Map<number, { x: number; y: number }>());
  const dragged = useRef(false);

  /** A pointer position in the drawing's own units, whatever size the map is shown at. */
  const toBox = (clientX: number, clientY: number) => {
    const m = svg.current?.getScreenCTM();
    if (!m) {
      return { x: width / 2, y: height / 2 };
    }
    const p = new DOMPoint(clientX, clientY).matrixTransform(m.inverse());
    return { x: p.x, y: p.y };
  };

  // The wheel zooms around the pointer. React's wheel listener is passive, so this one is set by hand to stop the page scrolling.
  useEffect(() => {
    const el = svg.current;
    if (!el) {
      return;
    }
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const p = toBox(e.clientX, e.clientY);
      setView((v) =>
        zoomAt(v, e.deltaY < 0 ? 1.15 : 1 / 1.15, p.x, p.y, width, height),
      );
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => {
      el.removeEventListener("wheel", onWheel);
    };
  }, []);

  const onPointerDown = (e: ReactPointerEvent<SVGSVGElement>) => {
    pointers.current.set(e.pointerId, toBox(e.clientX, e.clientY));
    dragged.current = false;
  };
  const onPointerMove = (e: ReactPointerEvent<SVGSVGElement>) => {
    const before = pointers.current.get(e.pointerId);
    if (!before) {
      return;
    }
    const now = toBox(e.clientX, e.clientY);
    const others = [...pointers.current.entries()]
      .filter(([id]) => id !== e.pointerId)
      .map(([, p]) => p);
    const other = others[0];
    if (other) {
      // Pinch: zoom by how much the two fingers moved apart, around the point between them.
      const was = Math.hypot(before.x - other.x, before.y - other.y) || 1;
      const is = Math.hypot(now.x - other.x, now.y - other.y) || 1;
      dragged.current = true;
      setView((v) =>
        zoomAt(
          v,
          is / was,
          (now.x + other.x) / 2,
          (now.y + other.y) / 2,
          width,
          height,
        ),
      );
    } else {
      const dx = now.x - before.x;
      const dy = now.y - before.y;
      if (!dragged.current && Math.hypot(dx, dy) < 4) {
        return;
      }
      dragged.current = true;
      setView((v) => panBy(v, dx, dy, width, height));
    }
    pointers.current.set(e.pointerId, now);
  };
  const onPointerEnd = (e: ReactPointerEvent<SVGSVGElement>) => {
    pointers.current.delete(e.pointerId);
  };
  const zoomBy = (factor: number) => {
    setView((v) => zoomAt(v, factor, width / 2, height / 2, width, height));
  };
  const { nodes, links, rows } = useMemo(() => {
    const g = buildGraph(topology, opts);
    if (mode === "web") {
      return {
        nodes: layout(g.nodes, g.links, width, height),
        links: g.links,
        rows: [] as TierRow[],
      };
    }
    return { ...tiers(g.nodes, g.links, width, height), links: g.links };
  }, [topology, opts, mode]);
  const at = new Map(nodes.map((n) => [n.id, n]));
  const near = (l: GraphLink) =>
    hover === undefined || l.a === hover || l.b === hover;
  const nearNode = (id: string) =>
    hover === undefined ||
    id === hover ||
    links.some((l) => near(l) && (l.a === id || l.b === id));

  return (
    <div className="topo-wrap">
      <div className="range-picker topo-zoom" role="group" aria-label="Zoom">
        <button
          type="button"
          className="range-option"
          aria-label="Zoom out"
          onClick={() => {
            zoomBy(1 / 1.4);
          }}
        >
          −
        </button>
        <button
          type="button"
          className="range-option"
          onClick={() => {
            setView(fit);
          }}
        >
          Fit
        </button>
        <button
          type="button"
          className="range-option"
          aria-label="Zoom in"
          onClick={() => {
            zoomBy(1.4);
          }}
        >
          +
        </button>
      </div>
      <svg
        ref={svg}
        className="topo"
        viewBox={`0 0 ${String(width)} ${String(height)}`}
        role="img"
        aria-label="Network graph. Drag to move it; scroll, pinch or use the buttons to zoom."
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerEnd}
        onPointerCancel={onPointerEnd}
        onPointerLeave={onPointerEnd}
      >
        <defs>
          <marker
            id="topo-arrow"
            viewBox="0 0 10 10"
            refX="10"
            refY="5"
            markerWidth="7"
            markerHeight="7"
            orient="auto"
          >
            <path d="M0,0 L10,5 L0,10 z" className="topo-arrow" />
          </marker>
        </defs>
        <g transform={transformOf(view)}>
          {rows.map((r, i) =>
            // One rule and one name per kind: on the first of its rows.
            rows[i - 1]?.kind === r.kind ? null : (
              <g key={`${r.kind}-${String(i)}`} className="topo-tier">
                <line x1={0} y1={r.y} x2={width} y2={r.y} />
                <text x={8} y={r.y - 6}>
                  {tierLabel[r.kind]}
                </text>
              </g>
            ),
          )}
          {links.map((l) => {
            const a = at.get(l.a);
            const b = at.get(l.b);
            if (!a || !b) {
              return null;
            }
            // Point the arrow at the server, stopping at its mark.
            const [from, to] = l.server === l.a ? [b, a] : [a, b];
            const end = l.server ? radius[to.kind] + 3 : 0;
            const title =
              l.kind === "connection"
                ? `${from.name} → ${to.name}: port ${l.ports.map((p) => portWithService(p, l.services[p])).join(", ")} (${String(l.count)} connection${l.count === 1 ? "" : "s"})`
                : `${a.name} and ${b.name} are neighbours`;
            // In tiers, a link along a row that would run through a node between its ends arcs over it.
            const lo = Math.min(from.x, to.x);
            const hi = Math.max(from.x, to.x);
            const over =
              rows.length > 0 &&
              from.y === to.y &&
              nodes.some((n) => n.y === from.y && n.x > lo && n.x < hi);
            if (over) {
              const rise = Math.min(70, 24 + (hi - lo) * 0.08);
              const cx = (from.x + to.x) / 2;
              const cy = from.y - 2 * rise;
              const d = Math.hypot(to.x - cx, to.y - cy) || 1;
              const x2 = to.x - ((to.x - cx) / d) * end;
              const y2 = to.y - ((to.y - cy) / d) * end;
              return (
                <g
                  key={`${l.a}|${l.b}`}
                  className={near(l) ? undefined : "dim"}
                >
                  <path
                    className={`topo-link ${l.kind}`}
                    d={`M${String(from.x)},${String(from.y)} Q${String(cx)},${String(cy)} ${String(x2)},${String(y2)}`}
                    markerEnd={l.server ? "url(#topo-arrow)" : undefined}
                  >
                    <title>{title}</title>
                  </path>
                  {l.ports.length ? (
                    <PortLabel
                      x1={lo}
                      y1={from.y - rise}
                      x2={hi}
                      y2={from.y - rise}
                      ports={l.ports}
                      services={l.services}
                    />
                  ) : null}
                </g>
              );
            }
            const d = Math.hypot(to.x - from.x, to.y - from.y) || 1;
            const x2 = to.x - ((to.x - from.x) / d) * end;
            const y2 = to.y - ((to.y - from.y) / d) * end;
            return (
              <g key={`${l.a}|${l.b}`} className={near(l) ? undefined : "dim"}>
                <line
                  className={`topo-link ${l.kind}`}
                  x1={from.x}
                  y1={from.y}
                  x2={x2}
                  y2={y2}
                  markerEnd={l.server ? "url(#topo-arrow)" : undefined}
                >
                  <title>{title}</title>
                </line>
                {l.ports.length ? (
                  <PortLabel
                    x1={from.x}
                    y1={from.y}
                    x2={to.x}
                    y2={to.y}
                    ports={l.ports}
                    services={l.services}
                  />
                ) : null}
              </g>
            );
          })}
          {nodes.map((n) => {
            const device = n.kind === "device" ? n.device_id : undefined;
            const open = device
              ? () => {
                  // The click that ends a drag moves the map; it does not open a device.
                  if (dragged.current) {
                    dragged.current = false;
                    return;
                  }
                  onDevice(device);
                }
              : undefined;
            return (
              <g
                key={n.id}
                className={`topo-item${device ? " clickable" : ""}${nearNode(n.id) ? "" : " dim"}`}
                transform={`translate(${String(n.x)} ${String(n.y)})`}
                tabIndex={device ? 0 : undefined}
                role={device ? "button" : undefined}
                aria-label={device ? `Open ${n.name}` : undefined}
                onClick={open}
                onKeyDown={(e) => {
                  if (open && (e.key === "Enter" || e.key === " ")) {
                    e.preventDefault();
                    open();
                  }
                }}
                onMouseEnter={() => {
                  setHover(n.id);
                }}
                onMouseLeave={() => {
                  setHover(undefined);
                }}
              >
                <Glyph kind={n.kind} reports={n.reports} />
                <text
                  className={`topo-label ${n.kind}`}
                  y={radius[n.kind] + 14}
                >
                  {n.name.length > 22 ? `${n.name.slice(0, 21)}…` : n.name}
                </text>
                {hover === n.id && n.ip && n.ip !== n.name ? (
                  <text className="topo-addr" y={radius[n.kind] + 27}>
                    {n.ip}
                  </text>
                ) : null}
                <title>{`${n.name} (${n.kind}${n.ip ? `, ${n.ip}` : ""})`}</title>
              </g>
            );
          })}
        </g>
      </svg>
    </div>
  );
}

/** A link's ports, at its middle and along it, kept upright. */
function PortLabel({
  x1,
  y1,
  x2,
  y2,
  ports,
  services,
}: {
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  ports: number[];
  services: Record<number, string>;
}) {
  let angle = (Math.atan2(y2 - y1, x2 - x1) * 180) / Math.PI;
  if (angle > 90) {
    angle -= 180;
  } else if (angle <= -90) {
    angle += 180;
  }
  const x = (x1 + x2) / 2;
  const y = (y1 + y2) / 2;
  // As many ports as fit between the two nodes' circles and labels (about 7px a character).
  const room = Math.hypot(x2 - x1, y2 - y1) - 60;
  return (
    <text
      className="topo-port"
      x={x}
      y={y}
      dy="-4"
      transform={`rotate(${angle.toFixed(1)} ${x.toFixed(1)} ${y.toFixed(1)})`}
    >
      {portsLabel(ports, Math.floor(room / 7), services)}
    </text>
  );
}

/**
 * The map before any agent reports edges: a scan shows what is on the LAN at once, and Neighbors on
 * a device fills the map.
 */
function NoEdges() {
  return (
    <p className="muted small network-map-empty">
      No device reports its neighbours yet. To draw who talks to whom here,
      turn Neighbors on in a Linux device&apos;s Capabilities card.
    </p>
  );
}
