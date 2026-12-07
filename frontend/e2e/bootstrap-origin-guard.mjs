export async function guardBootstrapOrigin(context, origin) {
  await context.route('**/*', async route => {
    if (new URL(route.request().url()).origin !== origin) return route.abort();
    // Fetch without following redirects; never hand a redirect to the browser.
    const response = await route.fetch({ maxRedirects: 0 });
    if (response.status() >= 300 && response.status() < 400) {
      await response.dispose();
      return route.abort();
    }
    await route.fulfill({ response });
    await response.dispose();
  });
}
