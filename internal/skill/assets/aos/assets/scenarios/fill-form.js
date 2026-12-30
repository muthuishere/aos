// Fill the fields of a desktop app by their labels, without taking the person's focus.
// Submits only when you name the button: leave "submit" out and let the person look first.
// input: {"app": "Contacts", "fields": {"Name": "Jane Doe", "Email": "jane@example.com"}, "submit": "Save"}
// value: {filled: [...], submitted}
const { app, fields, submit } = input
const filled = []
for (const [label, text] of Object.entries(fields)) {
  await ops["mouse-click"]({ app, find: label })
  await ops["key-type"]({ args: [text], app, verify: true })
  filled.push(label)
}
if (submit) await ops["mouse-click"]({ app, find: submit, role: "button" })
;({ filled, submitted: Boolean(submit) })
