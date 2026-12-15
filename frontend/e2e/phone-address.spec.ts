import { expect, test } from '@playwright/test';
import { isAppleDevice, isHandheld, isLoopbackHost, isPrivateHost, phoneWay } from '../src/phone-address.js';

const iPhone = 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1';
const android = 'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Mobile Safari/537.36';
// iPadOS in desktop mode reports a Mac user agent; the touch screen is what gives it away.
const iPadDesktopMode = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15';
const mac = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15';

// The handheld card uses the same states as the phone card, so these cases are
// the ones the single card must show honestly.
test('a handheld on a secure address shows the Home Screen step only when push is missing', () => {
  expect(phoneWay('factory.example.test', true, false, isAppleDevice(iPhone, 'iPhone', 0))).toBe('home-screen');
  expect(phoneWay('factory.example.test', true, true, isAppleDevice(iPhone, 'iPhone', 0))).toBe('ready');
});

test('a handheld on an insecure address is told the address is the problem, with no Home Screen step', () => {
  expect(phoneWay('192.168.1.20', false, false, isAppleDevice(iPhone, 'iPhone', 0))).toBe('insecure');
  expect(phoneWay('192.168.1.20', false, false, isAppleDevice(android, 'Linux armv8l', 5))).toBe('insecure');
});

test('a handheld on a secure address whose browser has no push is told the browser is the cause', () => {
  expect(phoneWay('factory.example.test', true, false, isAppleDevice(android, 'Linux armv8l', 5))).toBe('no-push');
});

test('an iPadOS desktop-mode browser is an Apple device, and a Mac without a touch screen is not', () => {
  expect(isAppleDevice(iPadDesktopMode, 'MacIntel', 5)).toBe(true);
  expect(isAppleDevice(mac, 'MacIntel', 0)).toBe(false);
  expect(isHandheld(iPadDesktopMode, 'MacIntel', 5)).toBe(true);
  expect(isHandheld(mac, 'MacIntel', 0)).toBe(false);
  expect(isHandheld(android, 'Linux armv8l', 5)).toBe(true);
});

// These check the pure address helpers the Requests board uses to decide what
// a phone can do. They run without a browser.
test('loopback hosts are recognised in every form a browser reports', () => {
  for (const host of ['localhost', 'LOCALHOST', 'localhost.', '127.0.0.1', '127.8.9.10', '[::1]', '::1', '[::ffff:127.0.0.1]', '[::ffff:7f00:1]']) {
    expect(isLoopbackHost(host), host).toBe(true);
  }
});

test('real hosts and look-alike names are not loopback', () => {
  for (const host of ['factory.example.test', 'localhost.example.test', '192.168.1.20', '[::ffff:192.168.1.2]', '10.0.0.5', '[fd00::5]']) {
    expect(isLoopbackHost(host), host).toBe(false);
  }
});

test('phoneWay tells the cause apart: address, this browser, or the iPhone step', () => {
  // Loopback is always "local", whatever the browser can do.
  expect(phoneWay('[::1]', false, false, false)).toBe('local');
  expect(phoneWay('localhost.', true, true, true)).toBe('local');
  // A real host on a secure page with push is ready for the phone.
  expect(phoneWay('factory.example.test', true, true, false)).toBe('ready');
  // An iPhone or iPad without push needs the Home Screen step first.
  expect(phoneWay('factory.example.test', true, false, true)).toBe('home-screen');
  // A secure page whose browser has no push: the cause is this browser, not the address.
  expect(phoneWay('factory.example.test', true, false, false)).toBe('no-push');
  // A page that is not secure is the address's problem.
  expect(phoneWay('192.168.1.20', false, false, false)).toBe('insecure');
  expect(phoneWay('192.168.1.20', false, false, true)).toBe('insecure');
});

// A private or local host is one a phone on another network usually cannot reach.
test('private, local and single-label hosts are named as private, and public names are not', () => {
  for (const host of ['10.1.2.3', '172.25.0.2', '172.16.0.1', '172.31.255.255', '192.168.1.20', '127.0.0.1', 'localhost', 'nas.local', 'api.internal', '::1', '[::1]', 'fd12:3456::1', 'fc00::1', 'fe80::1', 'febf::1', 'nas', 'Factory-Box', 'localhost.', 'NAS.LOCAL.', 'FD00::1', '[fe80::1]']) {
    expect(isPrivateHost(host), host).toBe(true);
  }
  for (const host of ['ntfy.example.com', 'ntfy.sh', '8.8.8.8', '172.15.0.1', '172.32.0.1', '11.0.0.1', '2001:db8::1', 'fec0::1', 'example.localhost.com', 'ntfy.sh.', 'fd::1', 'fc::1', 'fd0::1', 'fe8::1']) {
    expect(isPrivateHost(host), host).toBe(false);
  }
});
