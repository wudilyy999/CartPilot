import { App } from 'antd'
import { useState } from 'react'
import { api, download } from './api'

type ExportTask = { task_id: string; status: 'running' | 'succeeded'; download_url?: string }

/** 异步导出：创建任务后轮询，完成即下载；同时会生成一条站内信，离开页面后也能在消息里下载。 */
export function useExport(path: string) {
  const { message } = App.useApp()
  const [running, setRunning] = useState(false)

  async function start(body: unknown) {
    setRunning(true)
    try {
      const created = await api<ExportTask>(path, { method: 'POST', body })
      message.info('导出任务已创建，生成后会自动下载')
      let task = created
      while (task.status === 'running') {
        await new Promise((resolve) => setTimeout(resolve, 1000))
        task = await api<ExportTask>(`/exports/${created.task_id}`)
      }
      await download(task.download_url!)
    } catch (error) {
      message.error((error as Error).message)
    } finally {
      setRunning(false)
    }
  }

  return { start, running }
}
