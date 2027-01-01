import { expect, it } from 'vitest'
import { botJourney } from './bot-journey'

it('区分代理转发与实际进退服，忽略同名前缀和聊天内容，按时间去重排列', () => {
  const event = (message: string, id: number, n: number) => ({
    message, log_source_id: 'inst:' + id + '/file', event_time_utc: '2027-01-01T10:00:0' + n + 'Z',
  })
  const events = [
    event('[Server thread/INFO]: Test1 joined the game', 3, 5),
    event('[Test1] <-> ServerConnector [zone] has connected', 1, 4),
    event('[Server thread/INFO]: Test1 lost connection: Disconnected', 2, 4),
    event('[Server thread/INFO]: Test1 joined the game', 2, 2),
    event('[Server thread/INFO]: Test1 joined the game', 2, 2),
    event('[Test1,/localhost] <-> InitialHandler has connected', 1, 1),
    event('[Server thread/INFO]: <Chat> Test1 joined the game', 4, 3),
    event('OtherTest1 joined the game', 4, 3),
  ]
  const hops = botJourney(events, 'test1')
  expect(hops.map(item => [item.action, item.instanceId])).toEqual([['login', 1], ['join', 2], ['leave', 2], ['route', 1], ['join', 3]])
  expect(hops[3]?.alias).toBe('zone')
  expect(botJourney(events, '.*')).toEqual([])
})
