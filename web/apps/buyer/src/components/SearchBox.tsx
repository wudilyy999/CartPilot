import * as Popover from '@radix-ui/react-popover'
import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { clsx } from 'clsx'
import { Search, TrendingUp } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import { client } from '../lib/api'

/** 搜索框：空输入显示热搜（B-SRCH-03），输入时联想（B-SRCH-02，防抖 200ms）。 */
export function SearchBox({ initial = '', large, autoFocus, className }: { initial?: string; large?: boolean; autoFocus?: boolean; className?: string }) {
  const navigate = useNavigate()
  const [text, setText] = useState(initial)
  const [debounced, setDebounced] = useState(initial)
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(-1)
  const listId = useId()
  useEffect(() => setText(initial), [initial])
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(text.trim()), 200)
    return () => clearTimeout(timer)
  }, [text])
  const hot = useQuery({ queryKey: ['search-hot'], queryFn: () => client.request<{ items: string[] }>('/search/hot'), enabled: open, staleTime: 600_000 })
  const suggest = useQuery({ queryKey: ['suggest', debounced], queryFn: () => client.request<{ items: string[] }>('/search/suggest', { query: { q: debounced } }), enabled: open && Boolean(debounced), staleTime: 600_000 })
  const items = debounced ? (suggest.data?.items ?? []) : (hot.data?.items ?? [])

  function go(q: string) {
    const value = q.trim().slice(0, 100)
    setOpen(false)
    setActive(-1)
    void navigate({ to: '/search', search: value ? { q: value } : {} })
  }

  return (
    <Popover.Root open={open && items.length > 0} onOpenChange={setOpen}>
      <Popover.Anchor asChild>
        <form
          role="search"
          className={clsx('b-search', large && 'is-large', className)}
          onSubmit={(event) => {
            event.preventDefault()
            go(active >= 0 ? items[active] : text)
          }}
        >
          <Search aria-hidden />
          <input
            type="search"
            value={text}
            maxLength={100}
            autoFocus={autoFocus}
            placeholder="搜索商品、品牌"
            aria-label="搜索商品"
            role="combobox"
            aria-expanded={open && items.length > 0}
            aria-controls={listId}
            aria-activedescendant={active >= 0 ? `${listId}-${active}` : undefined}
            onFocus={() => setOpen(true)}
            onChange={(event) => {
              setText(event.target.value)
              setActive(-1)
              setOpen(true)
            }}
            onKeyDown={(event) => {
              if (event.key === 'ArrowDown') {
                event.preventDefault()
                setActive((i) => Math.min(items.length - 1, i + 1))
              } else if (event.key === 'ArrowUp') {
                event.preventDefault()
                setActive((i) => Math.max(-1, i - 1))
              } else if (event.key === 'Escape') {
                setOpen(false)
              }
            }}
          />
        </form>
      </Popover.Anchor>
      <Popover.Portal>
        <Popover.Content className="b-suggest" align="start" sideOffset={8} onOpenAutoFocus={(event) => event.preventDefault()} onInteractOutside={() => setOpen(false)}>
          <p className="b-suggest__label">{debounced ? '建议' : '大家都在搜'}</p>
          <ul id={listId} role="listbox">
            {items.map((item, index) => (
              <li key={item} id={`${listId}-${index}`} role="option" aria-selected={index === active}>
                <button type="button" className={clsx(index === active && 'is-active')} onMouseDown={(event) => event.preventDefault()} onClick={() => go(item)}>
                  {debounced ? <Search aria-hidden /> : <TrendingUp aria-hidden />}
                  {item}
                </button>
              </li>
            ))}
          </ul>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
}
