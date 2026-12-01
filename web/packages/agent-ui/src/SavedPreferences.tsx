import { type Client } from '@cartpilot/api-client'
import { useEffect, useState } from 'react'

interface Preference { id: string; content: string }

export function SavedPreferences({ client }: { client: Client }) {
  const [open, setOpen] = useState(false)
  return <details className="vc-ag-preferences" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>已保存的偏好</summary>
    {open && <PreferenceEntries client={client} />}
  </details>
}

function PreferenceEntries({ client }: { client: Client }) {
  const [items, setItems] = useState<Preference[]>()
  const [error, setError] = useState('')
  const [generation, setGeneration] = useState(0)
  const [selected, setSelected] = useState<string>()
  const [saving, setSaving] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    setError('')
    client.request<{ items: Preference[] }>('/agent/memories', { signal: controller.signal })
      .then(result => { if (!controller.signal.aborted) setItems(result.items) })
      .catch(() => { if (!controller.signal.aborted) setError('读取偏好失败，请重新加载。') })
    return () => controller.abort()
  }, [client, generation])

  async function forget(id: string) {
    setSaving(true)
    try {
      await client.request(`/agent/memories/${encodeURIComponent(id)}`, { method: 'DELETE' })
      setItems(previous => previous?.filter(item => item.id !== id))
      setSelected(undefined)
      setError('')
    } catch { setError('删除结果待核对，请重新加载。') }
    finally { setSaving(false) }
  }
  return <div>
    {error && <p role="alert">{error} <button type="button" onClick={() => setGeneration(value => value + 1)}>重新加载</button></p>}
    {!error && !items && <p role="status">正在读取偏好…</p>}
    {items?.length === 0 && <p>还没有保存的偏好。</p>}
    {items && items.length > 0 && <ul>{items.map(item => <li key={item.id}>
      <p>{item.content}</p>
      {selected === item.id ? <>
        <p>删除后，新的助手运行将不再自动带入这条偏好。</p>
        <button type="button" disabled={saving} onClick={() => void forget(item.id)}>确认删除</button>
        <button type="button" disabled={saving} onClick={() => setSelected(undefined)}>保留</button>
      </> : <button type="button" disabled={saving} onClick={() => setSelected(item.id)}>删除偏好</button>}
    </li>)}</ul>}
  </div>
}
