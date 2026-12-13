// Loopback addresses reach only the computer that runs Factory, never a phone.
// This module has no DOM access so the Playwright tests can import it directly.
export function isLoopbackHost(hostname: string) {
  const host = hostname.toLowerCase().replace(/^\[(.*)\]$/, '$1').replace(/\.$/, '');
  if (host === 'localhost' || host === '::1' || /^127\.\d+\.\d+\.\d+$/.test(host)) return true;
  // IPv4-mapped loopback, written either dotted or in the hex form browsers report.
  return /^::ffff:127\.\d+\.\d+\.\d+$/.test(host) || /^::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}$/.test(host);
}

// isPrivateHost is a host a phone on another network usually cannot reach: a private or
// local IPv4 or IPv6 address, localhost, a .local or .internal name, or a single-label name.
export function isPrivateHost(hostname: string) {
  const host = hostname.toLowerCase().replace(/^\[(.*)\]$/, '$1').replace(/\.$/, '');
  if (isLoopbackHost(host) || host === 'localhost' || host.endsWith('.local') || host.endsWith('.internal')) return true;
  if (host.includes(':')) return host === '::1' || /^f[cd][0-9a-f]{2}:/.test(host) || /^fe[89ab][0-9a-f]:/.test(host);
  const ipv4 = /^(\d{1,3})\.(\d{1,3})\.\d{1,3}\.\d{1,3}$/.exec(host);
  if (ipv4) {
    const first = Number(ipv4[1]);
    const second = Number(ipv4[2]);
    return first === 10 || first === 127 || (first === 172 && second >= 16 && second <= 31) || (first === 192 && second === 168);
  }
  return !host.includes('.');
}

export type PhoneWay = 'local' | 'ready' | 'home-screen' | 'no-push' | 'insecure';

// phoneWay says what a phone can do with the address this page was opened at.
// "local": only this computer can reach it. "insecure": the address is not a
// secure page, so no browser can register push there. "ready": this browser
// supports push, so the page can be opened on a phone and registered. "home-screen":
// an iPhone or iPad needs the Home Screen step first. "no-push": the address is
// secure but this browser cannot show notifications, so the cause is this browser.
export function phoneWay(hostname: string, secure: boolean, pushOk: boolean, apple: boolean): PhoneWay {
  if (isLoopbackHost(hostname)) return 'local';
  if (!secure) return 'insecure';
  if (pushOk) return 'ready';
  return apple ? 'home-screen' : 'no-push';
}

// isAppleDevice is an iPhone, iPod or iPad, including an iPad in desktop mode,
// which reports a Mac platform and has a touch screen.
export function isAppleDevice(userAgent: string, platform: string, touchPoints: number) {
  return /iPhone|iPad|iPod/.test(userAgent) || (platform === 'MacIntel' && touchPoints > 1);
}

// isHandheld is a phone or tablet: the device the person is holding.
export function isHandheld(userAgent: string, platform: string, touchPoints: number) {
  return isAppleDevice(userAgent, platform, touchPoints) || /Android|Mobi/i.test(userAgent);
}
