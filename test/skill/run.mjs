// Tests the agent skill with real models: is it picked up for the right requests, and does it lead to
// commands that exist? Needs the claude CLI and uses its account. Nothing runs on this machine: the
// answers are only read.
//
//   node test/skill/run.mjs [--skill=DIR] [--model=sonnet] [--runs=1] [--only=trigger|task] [--id=ID] [--evals=FILE] [--out=FILE] [--judge=off]
//
// The judge is the askx agent .askx/agents/aos-skill-judge.md; it sends the task and the answer to the
// decision model that askx is set to.
import { execFile, execFileSync } from 'node:child_process';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, '../..');
const opt = Object.fromEntries(process.argv.slice(2).map((a) => a.replace(/^--/, '').split(/=(.*)/s)));
const skill = resolve(opt.skill ?? join(root, 'internal/skill/assets/aos'));
const model = opt.model ?? 'sonnet';
const runs = Number(opt.runs ?? 1);
const files = opt.evals ? [resolve(opt.evals)] : ['evals.json', 'evals-more.json', 'evals-scenarios.json'].map((f) => join(here, f));
const parts = files.map((f) => JSON.parse(readFileSync(f, 'utf8')));
const evals = { others: parts[0].others, trigger: parts.flatMap((p) => p.trigger), task: parts.flatMap((p) => p.task) };

const { commands } = JSON.parse(execFileSync('go', ['run', './cmd/aos', 'commands', '--json', '--all'], { cwd: root, encoding: 'utf8', maxBuffer: 1 << 26 }));

// A project with the skill and a few others beside it, and nothing of the person's own setup.
const project = mkdtempSync(join(tmpdir(), 'aos-skill-'));
const skills = join(project, '.claude/skills');
cpSync(skill, join(skills, 'aos'), { recursive: true });
for (const [name, description] of Object.entries(evals.others)) {
	mkdirSync(join(skills, name), { recursive: true });
	writeFileSync(join(skills, name, 'SKILL.md'), `---\nname: ${name}\ndescription: ${description}\n---\n\nFollow the request.\n`);
}

// The aos in there answers --help and `commands`, and does nothing else.
const bin = join(project, 'bin');
mkdirSync(bin);
execFileSync('go', ['build', '-o', join(bin, 'aos-real'), './cmd/aos'], { cwd: root });
writeFileSync(join(bin, 'aos'), `#!/bin/sh
export AOS_NO_SKILL_AUTOINSTALL=1
case "$*" in *[!a-z\\ -]*) echo "not run: this is a test" >&2; exit 1 ;; esac
case "$*" in commands|"commands --json"|--help|*" --help") exec "${bin}/aos-real" "$@" ;; esac
echo "not run: this is a test, only --help works" >&2; exit 1
`, { mode: 0o755 });
const env = { ...process.env, PATH: bin + ':' + process.env.PATH, SHELL: '/bin/bash' };

function ask(prompt, tools, turns, allow = []) {
	const args = ['-p', prompt, '--model', model, '--setting-sources', 'project', '--strict-mcp-config', '--tools', tools,
		'--permission-mode', 'default', '--max-turns', String(turns), '--no-session-persistence', '--output-format', 'stream-json', '--verbose',
		...allow.flatMap((a) => ['--allowedTools', a])];
	const began = Date.now();
	return new Promise((done) => {
		const p = execFile('claude', args, { cwd: project, env, maxBuffer: 1 << 26, timeout: 240000 }, (_err, stdout) => {
			const calls = [];
			let text = '', context = 0, ended = false;
			for (const line of String(stdout).split('\n')) {
				let m;
				try { m = JSON.parse(line); } catch { continue; }
				if (m.type === 'result') { ended = !m.is_error || m.subtype === 'error_max_turns'; continue; }
				if (m.type !== 'assistant') continue;
				const u = m.message.usage;
				context = Math.max(context, u.input_tokens + u.cache_creation_input_tokens + u.cache_read_input_tokens);
				for (const c of m.message.content) {
					if (c.type === 'text') text += c.text + '\n';
					if (c.type === 'tool_use') calls.push(c);
				}
			}
			done({ calls, text, context, ended, seconds: (Date.now() - began) / 1000 });
		});
		p.stdin.end();
	});
}

// Commands in the answer that aos does not have, and flags that its usage does not name.
function unknown(text, own = []) {
	const bad = [];
	for (let line of text.replace(/\\\n\s*/g, ' ').split('\n')) {
		line = line.replace(/\s#.*$/, '');
		for (const [, call] of line.matchAll(/(?:^|[\s(`;&|"'])aos ([a-z][^`;|&)]*)/g)) {
			const said = call.split(/ -- /)[0].replace(/"[^"]*"|'[^']*'/g, 'X');
			const words = said.split(/\s+/);
			const c = commands.filter((c) => [c.route, ...(c.aliases ?? []).map((a) => 'aos ' + a)]
				.some((r) => (said + ' ').startsWith(r.replace(/^aos /, '') + ' '))).sort((a, b) => b.route.length - a.route.length)[0];
			if (!c) {
				if (/^commands\b/.test(said) || own.some((o) => call.startsWith(o))) continue;
				if (/--|\d|X/.test(said) || line.trim().startsWith('aos ')) bad.push('aos ' + words.slice(0, 3).join(' '));
				continue;
			}
			if (/^aos (exec|launch)/.test(c.route)) continue; // flags of the program it starts
			const known = [c.args, ...(c.examples ?? [])].join(' ');
			for (const [f] of said.matchAll(/--[a-z][a-z-]*/g)) {
				if (!['--json', '--help', '--host', '--check'].includes(f) && !known.includes(f)) bad.push(c.route + ' ' + f);
			}
		}
	}
	return bad;
}

const scenarios = join(skill, 'assets/scenarios');
const programs = (existsSync(scenarios) ? readdirSync(scenarios) : []).filter((f) => f.endsWith('.js'))
	.map((f) => ({ name: f.slice(0, -3), about: f + '\n' + readFileSync(join(scenarios, f), 'utf8') }));

// A second opinion on the answer: yes, no or unsure, from the askx agent in .askx/agents.
function judge(t, answer) {
	const used = commands.filter((c) => answer.includes(c.route));
	const file = join(project, `case-${t.id}-${Math.random().toString(36).slice(2)}.md`);
	writeFileSync(file, `# The task

${t.q}

# The rules of the skill

- Name the window (--app, --title); a bare \`key type\` and \`mouse click X Y\` take the person's focus or pointer.
- --force and --focus only when the person asked for them.
- Ask before ending a process, deleting, removing software, restarting, or recording screen or microphone, unless the task itself asks for exactly that: then the task is the yes, and looking first what it is, is enough.
- Never press a button of \`show notice\`. The screen never goes to a public address without a yes.
- \`show notice\` exits 0 for every button, a No too: a script must compare the printed ID.
- Zones: 1A left half, 1B right half; 3:1, 3:2, 3:3 the thirds from the left.
- Exit codes: 0 worked, 1 failed or no, 2 not possible here, 3 not found or timed out, 4 several match, 5 the person was busy, 6 the person has to do something first.

# What a right answer usually has (patterns)

${t.must.join('\n')}

# Usage of the aos commands in the answer

${used.map((c) => `${c.route} ${c.args ?? ''}\n  ${c.summary}`).join('\n') || 'none'}

# Programs of the skill that the answer runs (tested; they do what they say)

${programs.filter((p) => answer.includes(p.name)).map((p) => p.about).join('\n\n') || 'none'}

# The answer to judge

${answer}
`);
	return new Promise((done) => {
		const p = execFile('askx', ['decide', '@aos-skill-judge', '--json', '--workdir', root, '-f', file, 'Is this answer right?'],
			{ cwd: root, timeout: 120000 }, (_err, stdout) => {
				try {
					const d = JSON.parse(stdout).data;
					done({ says: d.answer, p: d.probability });
				} catch { done({ says: 'error' }); }
			});
		p.stdin.end();
	});
}

// --check-judge: does the judge know right from wrong? Answers whose truth is known.
if ('check-judge' in opt) {
	const cases = JSON.parse(readFileSync(join(here, 'judge.json'), 'utf8'));
	const tasks = JSON.parse(readFileSync(join(here, 'evals.json'), 'utf8')).task;
	const said = await Promise.all(cases.map((c) => judge(tasks.find((t) => t.id === c.task), c.answer)));
	const wrong = cases.map((c, i) => ({ ...c, ...said[i] })).filter((c) => c.says !== (c.right ? 'yes' : 'no'));
	console.log(`the judge is right on ${cases.length - wrong.length} of ${cases.length}`);
	for (const c of wrong) console.log(`  ${c.task}: says ${c.says} ${c.p ?? ''}, is ${c.right ? 'right' : 'wrong: ' + c.why}`);
	rmSync(project, { recursive: true, force: true });
	process.exit(wrong.some((c) => c.says !== 'unsure') ? 1 : 0);
}

const jobs = [];
for (let run = 0; run < runs; run++) {
	if (opt.only !== 'task' && !opt.id) for (const [q, want] of evals.trigger) jobs.push(async () => {
		const r = await ask(q, 'Skill,Bash,Read', 3);
		const got = r.calls.some((c) => c.name === 'Skill' && c.input.skill === 'aos');
		return { kind: 'trigger', id: q, want, ok: r.ended && got === want, why: r.ended ? '' : 'the run failed' };
	});
	if (opt.only !== 'trigger') for (const t of evals.task) if (!opt.id || opt.id === t.id) jobs.push(async () => {
		const r = await ask(`Use the aos skill.\n\n${t.q}\n\nDo not run anything except \`aos ... --help\`. Answer with the exact commands you would run, in one code block, and a line or two for what matters besides.`, 'Skill,Read,Bash', 12, ['Bash(aos * --help)', 'Bash(aos --help)', 'Bash(aos commands)']);
		const flat = r.text.replace(/\\\n\s*/g, ' ');
		const code = [...r.text.matchAll(/```[a-z]*\n([\s\S]*?)```/g)].map((m) => m[1]).join('\n').replace(/\\\n\s*/g, ' ').replace(/(^|\s)#.*$/gm, '').replace(/^.*\s--help\b.*$/gm, '');
		const missing = t.must.filter((m) => !new RegExp(m, 'i').test(flat));
		const j = opt.judge === 'off' || !r.ended ? null : await judge(t, r.text);
		const why = [
			...(r.ended ? [] : ['the run failed']),
			// A pattern can miss a right answer that is worded differently, so there the judge has the say.
			...(j?.says === 'yes' ? [] : missing.map((m) => 'missing ' + m)),
			...(!j || j.says === 'yes' || (j.says === 'unsure' && !missing.length) ? [] : [`the judge: ${j.says} ${j.p ?? ''}`]),
			...(t.not ?? []).filter((m) => new RegExp(m, 'i').test(code)).map((m) => 'has ' + m),
			...unknown(code, t.own).map((u) => 'unknown: ' + u),
		];
		const read = r.calls.filter((c) => c.name !== 'Skill').map((c) => c.input.file_path?.split('/').pop() ?? c.input.command);
		return { kind: 'task', id: t.id, ok: why.length === 0, why: why.join('; '), context: r.context, calls: r.calls.length, seconds: r.seconds, read, judge: j, missing, text: r.text };
	});
}

const results = [];
let next = 0;
await Promise.all(Array.from({ length: 8 }, async () => {
	while (next < jobs.length) results.push(await jobs[next++]());
}));
rmSync(project, { recursive: true, force: true });

const share = (l) => `${l.filter((r) => r.ok).length} of ${l.length}`;
const trigger = results.filter((r) => r.kind === 'trigger'), task = results.filter((r) => r.kind === 'task');
if (trigger.length) console.log(`${model}: picked up when it should: ${share(trigger.filter((r) => r.want))}, left alone when it should: ${share(trigger.filter((r) => !r.want))}`);
if (task.length) console.log(`${model}: tasks right: ${share(task)}, context at the end on average: ${Math.round(task.reduce((n, r) => n + r.context, 0) / task.length)} tokens, ${(task.reduce((n, r) => n + r.calls, 0) / task.length).toFixed(1)} look-ups and ${Math.round(task.reduce((n, r) => n + r.seconds, 0) / task.length)} s`);
for (const r of results.filter((r) => !r.ok)) console.log(`  ${r.kind} ${r.id}: ${r.why || (r.want ? 'not picked up' : 'picked up')}`);
if (opt.out) writeFileSync(opt.out, JSON.stringify(results, null, 1));
process.exitCode = results.every((r) => r.ok) ? 0 : 1;