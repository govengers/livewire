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
    const { connection, clock, sockets, current } = down()
    expect(page.listeners()).toBe(2)
    page.visibility('visible')
    clock.advance(0)
    current().open()
    expect(page.listeners()).toBe(0)
    current().end(1006)
    expect(page.listeners()).toBe(2)
    clock.advance(400)
    current().end(1006)
    const before = sockets.length
    page.visibility('visible')
    clock.advance(10)
    expect(sockets).toHaveLength(before + 1) // a later outage is woken, too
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

  test('a wake right before the reconnect is due does not move it back', () => {
    const { clock, sockets } = down() // the sixth connect is due 120 ms after the fifth failed, 20 of them passed
    clock.advance(98)
    const before = sockets.length
    page.online()
    clock.advance(2)
    expect(sockets).toHaveLength(before + 1)
    clock.advance(300)
    expect(sockets).toHaveLength(before + 1)
  })

  test('a status listener that makes a request opens no second socket', () => {
    for (const heard of ['connecting', 'reconnecting'] as const) {
      const fakes = fakeSockets()
      const clock = new FakeClock()
      const connection = new LiveConnection({ url: 'wss://example.com/socket', WebSocket: fakes.Socket, reconnectDelay: 10, random: () => 0.5, clock })
      let asked = false
      connection.onStatus((status) => {
        if (status !== heard || asked) return
        asked = true
        connection.subscribe(parts, { limit: 1 }, { next: () => {}, error: () => {} })
      })
      connection.subscribe(parts, {}, { next: () => {}, error: () => {} })
      expect(fakes.sockets).toHaveLength(1)
      fakes.current().open()
      fakes.current().end(1006)
      expect(fakes.sockets).toHaveLength(1)
      page.visibility('visible')
      clock.advance(100)
      expect(fakes.sockets).toHaveLength(2)
      connection.end()
      expect(fakes.sockets.every((socket) => socket.readyState === 3)).toBe(true)
    }
  })

  test('a URL function that throws is a failed connect: reported, tried again, and over with end()', () => {
    let broken = false
    const reported: unknown[] = []
    const { connection, clock, sockets, current } = down({ url: () => { if (broken) throw new Error('no address'); return 'wss://example.com/socket' }, onError: (error) => reported.push(error) })
    broken = true
    page.visibility('visible')
    clock.advance(0)
    expect(sockets).toHaveLength(5)
    expect(reported).toHaveLength(1)
    expect(connection.status).toBe('reconnecting')
    broken = false
    clock.advance(1000)
    expect(sockets).toHaveLength(6)
    current().end(1006)
    broken = true
    clock.advance(1000)
    connection.end()
    expect(page.listeners()).toBe(0)
    const tries = reported.length
    clock.advance(1000)
    expect(reported).toHaveLength(tries)
  })

  test('a connection nobody needs any more goes idle and stops watching', () => {
    const fakes = fakeSockets()
    const clock = new FakeClock()
    const connection = new LiveConnection({ url: 'wss://example.com/socket', WebSocket: fakes.Socket, reconnectDelay: 10, random: () => 0.5, clock })
    const subscription = connection.subscribe(parts, {}, { next: () => {}, error: () => {} })
    fakes.current().end(1006)
    expect(page.listeners()).toBe(2)
    subscription.unsubscribe()
    clock.advance(10)
    fakes.current().end(1006)
    expect(connection.status).toBe('idle')
    expect(page.listeners()).toBe(0)
  })

  test('two wakes leave no timer behind', () => {
    const { connection, clock, sockets, current } = down()
    page.online()
    page.visibility('visible')
    clock.advance(0)
    if (sockets.length === 5) clock.advance(5)
    current().open()
    clock.advance(400)
    expect(connection.status).toBe('open')
  })

  test('a reconnect that is due first takes the wake timer with it', () => {
    const { connection, clock, current } = down()
    clock.advance(98)
    page.online()
    clock.advance(2)
    current().open()
    clock.advance(300)
    expect(connection.status).toBe('open')
  })

  test('a URL function that always throws is tried once a second, also at reconnectDelay 0, until end()', () => {
    const fakes = fakeSockets()
    const clock = new FakeClock()
    let tries = 0
    let broken = false
    const url = (): string => {
      if (!broken) return 'wss://example.com/socket'
      tries++
      throw new Error('no address')
    }
    const connection = new LiveConnection({ url, WebSocket: fakes.Socket, reconnectDelay: 0, clock, onError: () => {} })
    connection.subscribe(parts, {}, { next: () => {}, error: () => {} })
    fakes.current().open()
    broken = true
    fakes.current().end(1006)
    clock.advance(4500)
    expect(tries).toBe(5)
    connection.end()
    clock.advance(4500)
    expect(tries).toBe(5)
  })
})
