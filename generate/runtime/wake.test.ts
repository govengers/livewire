import { afterEach, beforeEach, describe, expect, test } from 'bun:test'
import { FakeClock, fakePage, fakeSockets } from './fakes'
import { LiveConnection, liveRead, type ListResponse, type LiveOptions } from './runtime'

const parts = liveRead<{ limit?: number }, ListResponse<{ id: string }>>({ target: 'parts', path: '/parts', pathParameters: [], list: true })

describe('a page that comes back', () => {
  let page: ReturnType<typeof fakePage>
  beforeEach(() => { page = fakePage() })
  afterEach(() => page.restore())

  /** A subscribed connection whose server went away: the fifth connect failed and the sixth waits 160 to 320 ms. */
  function down(options: Partial<LiveOptions> = {}) {
    const fakes = fakeSockets()
    const clock = new FakeClock()
    const connection = new LiveConnection({ url: 'wss://example.com/socket', WebSocket: fakes.Socket, reconnectDelay: 10, random: () => 0.5, clock, ...options })
    connection.subscribe(parts, {}, { next: () => {}, error: () => {} })
    fakes.current().open()
    fakes.current().end(1006)
    for (let failures = 1; failures < 5; failures++) {
      clock.advance(10 * 2 ** failures)
      fakes.current().end(1006)
    }
    clock.advance(20)
    expect(fakes.sockets).toHaveLength(5)
    expect(connection.status).toBe('reconnecting')
    return { connection, clock, ...fakes }
  }

  test('visible: connects at once', () => {
    const { connection, clock, sockets, current } = down()
    page.visibility('visible')
    clock.advance(0)
    expect(sockets).toHaveLength(6)
    current().open()
    expect(connection.status).toBe('open')
    clock.advance(400)
    expect(sockets).toHaveLength(6)
  })

  test('online: connects within reconnectDelay, spread by random', () => {
    const { clock, sockets } = down({ random: () => 0.5 })
    page.online()
    clock.advance(4)
    expect(sockets).toHaveLength(5)
    clock.advance(1)
    expect(sockets).toHaveLength(6)
  })

  test('hidden: waits on', () => {
    const { clock, sockets } = down()
    page.visibility('hidden')
    clock.advance(20)
    expect(sockets).toHaveLength(5)
  })

  test('flipping between hidden and visible connects at most once per reconnectDelay', () => {
    const { clock, sockets, current } = down()
    for (let time = 0; time < 100; time++) {
      page.visibility('hidden')
      page.visibility('visible')
      clock.advance(1)
      if (current().readyState === 0) current().end(1006)
    }
    expect(sockets.length).toBeGreaterThan(6)
    expect(sockets.length).toBeLessThanOrEqual(5 + 11)
  })

  test('an opening socket stays the only one, and if it fails the next delay is small', () => {
    const { clock, sockets, current } = down()
    clock.advance(400)
    expect(sockets).toHaveLength(6)
    page.online()
    page.visibility('visible')
    clock.advance(50)
    expect(sockets).toHaveLength(6)
    current().end(1006)
    clock.advance(20)
    expect(sockets).toHaveLength(7)
  })

  test('the page is watched only while a socket is missing', () => {
    const { connection, clock, current } = down()
    expect(page.listeners()).toBe(2)
    page.visibility('visible')
    clock.advance(0)
    current().open()
    expect(page.listeners()).toBe(0)
    current().end(1006)
    expect(page.listeners()).toBe(2)
    connection.end()
    expect(page.listeners()).toBe(0)
  })

  test('a connection that ended, or whose person changed meanwhile, opens no socket', () => {
    const ended = down()
    ended.connection.end()
    page.online()
    page.visibility('visible')
    ended.clock.advance(1000)
    expect(ended.sockets).toHaveLength(5)

    let who = 'dev:ada'
    const switched = down({ identity: () => who })
    who = 'dev:bob'
    page.visibility('visible')
    switched.clock.advance(1000)
    expect(switched.sockets).toHaveLength(5)
    expect(switched.connection.status).toBe('ended')
    expect(page.listeners()).toBe(0)
  })

  test('a status listener that ends the connection leaves no watcher', () => {
    const { connection, clock, current } = down()
    clock.advance(400)
    current().open()
    connection.onStatus((status) => { if (status === 'reconnecting') connection.end() })
    current().end(1006)
    expect(page.listeners()).toBe(0)
  })

  test('a computer clock set back does not stretch the delay', () => {
    const { clock, sockets } = down()
    clock.now = () => -3_600_000
    page.visibility('visible')
    clock.advance(10)
    expect(sockets).toHaveLength(6)
  })
})
