import { useQueryClient } from '@tanstack/react-query'
import { App } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { client } from './api'

export interface ShopEvent {
  type: 'ready' | 'new_order' | 'new_aftersale'
  resync?: boolean
  ref?: string
  time?: string
  title?: string
}

const SOUND_KEY = 'vc.merchant.sound'

export function useSoundSetting() {
  const [on, setOn] = useState(() => localStorage.getItem(SOUND_KEY) !== 'off')
  return [on, (next: boolean) => {
    localStorage.setItem(SOUND_KEY, next ? 'on' : 'off')
    setOn(next)
  }] as const
}

function chime() {
  const audio = new AudioContext()
  const gain = audio.createGain()
  gain.connect(audio.destination)
  gain.gain.setValueAtTime(0.0001, audio.currentTime)
  gain.gain.exponentialRampToValueAtTime(0.16, audio.currentTime + 0.02)
  gain.gain.exponentialRampToValueAtTime(0.0001, audio.currentTime + 0.7)
  for (const [i, freq] of [880, 1318.5].entries()) {
    const osc = audio.createOscillator()
    osc.type = 'sine'
    osc.frequency.value = freq
    osc.connect(gain)
    osc.start(audio.currentTime + i * 0.12)
    osc.stop(audio.currentTime + 0.7)
  }
}

/**
 * 店铺通知流（M-MSG-02）：新订单、新售后到达时刷新待办、消息与列表，弹出提醒并按设置播放提示音。
 * 断线后 3 秒用最后事件序号续传。返回本次会话收到的新事件数，供顶栏角标使用。
 */
export function useShopEvents(enabled: boolean, sound: boolean, onOpen: (link: string) => void) {
  const queryClient = useQueryClient()
  const { notification } = App.useApp()
  const [live, setLive] = useState<'connecting' | 'open' | 'retrying'>('connecting')
  const soundRef = useRef(sound)
  soundRef.current = sound
  const openRef = useRef(onOpen)
  openRef.current = onOpen

  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    let lastId: string | undefined
    let timer: ReturnType<typeof setTimeout> | undefined

    function handle(event: ShopEvent) {
      if (event.type === 'ready') {
        if (event.resync) {
          for (const key of ['todos', 'messages', 'orders', 'aftersales']) {
            void queryClient.invalidateQueries({ queryKey: [key] })
          }
        }
        setLive('open')
        return
      }
      void queryClient.invalidateQueries({ queryKey: ['todos'] })
      void queryClient.invalidateQueries({ queryKey: ['messages'] })
      void queryClient.invalidateQueries({ queryKey: [event.type === 'new_order' ? 'orders' : 'aftersales'] })
      const link = event.type === 'new_order' ? `/orders/${event.ref}` : `/aftersale/${event.ref}`
      notification.open({
        key: `${event.type}:${event.ref}`,
        title: event.title,
        description: event.type === 'new_order' ? `订单 ${event.ref} 已支付，请在 48 小时内发货。` : `售后单 ${event.ref} 等待处理。`,
        placement: 'bottomRight',
        onClick: () => openRef.current(link),
        className: 'm-notify',
      })
      if (soundRef.current) chime()
    }

    function connect() {
      client
        .stream<ShopEvent>(
          '/events',
          (event, id) => {
            if (id) lastId = id
            handle(event)
          },
          { lastEventId: lastId, signal: controller.signal },
        )
        .catch((error: unknown) => {
          if (controller.signal.aborted) return
          console.warn('通知流中断，3 秒后续传', error)
        })
        .finally(() => {
          if (controller.signal.aborted) return
          setLive('retrying')
          timer = setTimeout(connect, 3000)
        })
    }
    connect()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [enabled, queryClient, notification])

  return live
}
