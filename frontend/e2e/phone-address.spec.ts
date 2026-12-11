import { expect, test } from '@playwright/test';
import { isLoopbackHost, phoneWay } from '../src/phone-address';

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
