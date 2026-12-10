export function submitSignOut(redirect?: string | null): void {
  // Submit a navigation so the browser can follow an identity provider redirect.
  const form = document.createElement("form");
  form.method = "post";
  form.action = redirect ? `/logout?redirect=${encodeURIComponent(redirect)}` : "/logout";
  document.body.append(form);
  form.submit();
  form.remove();
}
