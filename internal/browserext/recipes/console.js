// aos:summary=Console messages and uncaught errors of the page
// aos:kind=listen
const original = {};
for (const level of ["log", "info", "warn", "error"]) {
  original[level] = console[level];
  console[level] = (...args) => {
    original[level].apply(console, args);
    emit({ level, args });
  };
}
addEventListener("error", (e) => emit({ level: "uncaught", args: [e.message] }), { signal });
addEventListener("unhandledrejection", (e) => emit({ level: "unhandled", args: [String(e.reason)] }), { signal });
return () => Object.assign(console, original);
