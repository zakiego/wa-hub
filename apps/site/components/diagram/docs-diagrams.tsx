import {
  Code,
  Container,
  Database,
  KeyRound,
  LayoutDashboard,
  ListOrdered,
  Plug,
  RadioTower,
  ShieldCheck,
  Smartphone,
} from "lucide-react"
import type { ReactNode } from "react"
import { Arrow, Diagram, Fork, Join, Node } from "./primitives"

// The docs diagrams. Labels stay short: the prose around each diagram
// carries the numbers and the reasons. The MDX children are the text
// description, read by screen readers and kept in the markdown export.

type Props = { children: ReactNode }

export function HowItWorksDiagram({ children }: Props) {
  return (
    <Diagram description={children}>
      <Node icon={Smartphone} title="WhatsApp" detail="one linked device per number" />
      <Fork join>
        {[
          <Node key="a" stack icon={RadioTower} title="Ingest" detail="ingest-shop" />,
          <Node key="b" stack icon={RadioTower} title="Ingest" detail="ingest-personal" />,
          <Node key="c" stack icon={RadioTower} title="Ingest" detail="ingest-help" />,
        ]}
      </Fork>
      <Node icon={Database} title="Storage per number" detail="a database and a bucket each" />
      <Arrow />
      <Node icon={Container} title="App" detail="one container for every number" />
      <Fork>
        {[
          <Node key="rest" stack icon={Code} title="REST" detail="/v1" />,
          <Node key="mcp" stack icon={Plug} title="MCP" detail="/mcp" />,
          <Node key="dash" stack icon={LayoutDashboard} title="Dashboard" detail="/app" />,
        ]}
      </Fork>
    </Diagram>
  )
}

export function SendDiagram({ children }: Props) {
  return (
    <Diagram description={children}>
      <Join>
        {[
          <Node key="dash" stack icon={LayoutDashboard} title="Dashboard" detail="you press Send" />,
          <Node key="key" stack icon={KeyRound} title="API key" detail="with send" />,
          <Node key="mcp" stack icon={Plug} title="MCP client" detail="with send" />,
        ]}
      </Join>
      <Node icon={ShieldCheck} title="App checks" detail="policy.send, the send scope, the caps" />
      <Arrow label="queued" />
      <Node icon={ListOrdered} title="Outbox" detail="in that number's database" />
      <Arrow label="one at a time" />
      <Node icon={RadioTower} title="That number's ingest" detail="sends it at most once" />
      <Arrow />
      <Node icon={Smartphone} title="WhatsApp" detail="a plain text message" />
    </Diagram>
  )
}
