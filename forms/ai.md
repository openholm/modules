---
fits: [contact-form, lead-capture, order-request, feedback-form]
industries: [any]
setup: S
---
## For the client
Forms on the site's pages (contact, order, feedback): the visitor fills one in, the message lands in the admin's
Inbox and the team gets an e-mail or a Telegram message.

## Gives
- Editors build any number of forms per site in the admin, starting from a contact form, an order form or a blank
  one: up to 30 fields of nine kinds (short text, e-mail, phone, long text, drop-down, radio buttons, checkboxes,
  number, date), required marks, length, number and date limits, up to 30 choices per field, and labels, help texts,
  button and thank-you text in each language of the site.
- A form appears on a page through a form block; one form can sit on several pages.
- Visitors: the form works without JavaScript; on a mistake the page comes back with the errors and the input kept;
  after sending, the thank-you text.
- Built-in anti-spam without a CAPTCHA: a hidden field, a minimum fill time, a link count and a rate limit per sender
  address. Spam goes to a Spam folder, is kept 30 days and never notifies; a flood is refused.
- One Inbox per site with messages grouped by form: unread count, read and unread, an Archive for handled
  messages (kept until deleted), Spam, a private note, delete, and "Reply" that opens the editor's mail app. "Empty spam" clears the Spam folder of the site or of one form.
- Export of a folder (all forms or one) as a CSV file for a spreadsheet or a CRM: one column per field, dates in the
  site's time zone, comma-separated or semicolon-separated for Excel with European regional settings.
- Notifications per form to up to 5 e-mail addresses and one Telegram chat, sent in the background with retries; the
  delivery state shows on each message, and a test send checks the setup.
- Old messages stay readable after fields are renamed or removed. Messages store no IP address or browser data; the
  flood guard keeps only a keyed hash of the sender's address, for about an hour.
- An AI assistant can list, create and edit forms, but never reads messages or changes who is notified.

## Limits
- No file uploads or attachments.
- No multi-step forms, conditional fields, calculated fields or payments.
- No confirmation e-mail to the visitor; notifications go to the team only.
- No replying from the admin; replies go from the editor's own mail app.
- No webhooks, no CRM: messages leave Openholm only as a CSV export or through a module that forwards them.
- No CAPTCHA services; the anti-spam rules are fixed, not configurable.
- No statuses or assignees for messages; no history of form changes (a saved form is live at once).
- E-mail needs SMTP and Telegram needs a bot set up once for the installation.
- The fixed texts of the form (error messages, the default button and thank-you text) ship in English and Ukrainian;
  in other languages they fall back to the site's default language unless the theme adds them.

## Extension points
- `forms.submitted` event (M): a module in the client's repo reacts to every message that reaches the Inbox (send it to a CRM, a webhook or a sheet); the event carries the site, form and message ids only, so the module reads the message from the database itself.
- `forms.changed` event (S): a message was read, moved or deleted, or spam came or went; it carries the site id only.
- Template overrides `block/form` and `forms/field` in the theme (S): another form layout and field markup.
- Theme strings `i18n/<locale>.json` with `forms.` keys (S): other wording of the form's interface, or a language the module does not ship.
