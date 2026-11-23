import { Fragment, type ReactNode } from 'react'

function inline(text: string) {
  return text.split(/(\*\*[^*]+\*\*)/g).map((part, index) =>
    part.startsWith('**') && part.endsWith('**') ? <strong key={index}>{part.slice(2, -2)}</strong> : <Fragment key={index}>{part}</Fragment>,
  )
}

/** 助手回复只支持段落、有序/无序列表与加粗；不渲染任何 HTML。 */
export function Markdown({ text }: { text: string }) {
  const blocks: ReactNode[] = []
  for (const [index, block] of text.split(/\n{2,}/).entries()) {
    const lines = block.split('\n')
    if (lines.every((line) => /^\d+\.\s/.test(line))) blocks.push(<ol key={index}>{lines.map((line, i) => <li key={i}>{inline(line.replace(/^\d+\.\s/, ''))}</li>)}</ol>)
    else if (lines.every((line) => /^[-•]\s/.test(line))) blocks.push(<ul key={index}>{lines.map((line, i) => <li key={i}>{inline(line.slice(2))}</li>)}</ul>)
    else blocks.push(<p key={index}>{lines.map((line, i) => <Fragment key={i}>{i > 0 && <br />}{inline(line)}</Fragment>)}</p>)
  }
  return <div className="vc-ag-md">{blocks}</div>
}
