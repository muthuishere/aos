// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import starlightLlmsTxt from 'starlight-llms-txt';
import { readFileSync } from 'node:fs';

// Written by scripts/gen-commands.mjs, which runs the binary. Every count on
// this site comes from here, so no page can quote a number the registry has
// moved past. `npm run build` regenerates it before Astro starts.
const registry = JSON.parse(readFileSync('./src/data/registry.json', 'utf8'));
const surface = `${registry.commands} commands across ${registry.groups} groups`;

// Project GitHub Pages: https://muthuishere.github.io/aos
// The landing page is src/pages/index.astro — a full-viewport canvas, outside
// the Starlight layout on purpose. Starlight owns everything under /docs-ish
// slugs below it.
//
// starlight-sidebar-topics is deliberately NOT used here: it earns its place
// when a site has several parallel trees (toolnexus has one per language). This
// site has one flat set of pages, and a topic picker over a single topic is
// chrome with nothing behind it.
export default defineConfig({
	site: 'https://muthuishere.github.io',
	base: '/aos',
	// The addresses from before the pages were grouped by topic (v0.26.0). Links
	// to them are out there, in release notes and in older readmes.
	redirects: {
		'/what-it-is': '/aos/start/what-it-is/',
		'/what-it-is-not': '/aos/start/what-it-is-not/',
		'/quickstart': '/aos/start/quickstart/',
		'/install': '/aos/start/install/',
		'/command-surface': '/aos/start/command-surface/',
		'/agent-skill': '/aos/agents/skill/',
		'/mcp': '/aos/agents/mcp/',
		'/safety': '/aos/agents/safety/',
		'/extending': '/aos/agents/extending/',
		'/observability': '/aos/agents/observability/',
		'/tabs': '/aos/tabs/overview/',
		'/browser-ext': '/aos/browser-ext/overview/',
		'/show-notice': '/aos/ask/overview/',
		'/go-show': '/aos/ask/go/',
		'/watching': '/aos/watch/overview/',
		'/go-events': '/aos/watch/go/',
		'/host': '/aos/host/overview/',
		'/headless': '/aos/machines/headless/',
		'/remote-share': '/aos/machines/share-screen/',
		'/serve-files': '/aos/machines/serve-files/',
		'/capture-video': '/aos/record/demo/',
		'/characters': '/aos/record/characters/',
	},
	integrations: [
		starlight({
			title: 'aos',
			description:
				`One CLI over the machine that agents drive the same way you do — as an installed agent skill, or over MCP. ${surface}, on macOS, Windows and Linux.`,
			// The audience for this product is substantially agents, so the
			// llms.txt is load-bearing, not decoration.
			plugins: [
				starlightLlmsTxt({
					projectName: 'aos',
					description:
						`One CLI over the machine that agents drive the same way a person does: ${surface} covering windows, input, screen capture, files, shell commands, packages, network, audio, clipboard and services, on macOS, Windows and Linux.`,
					details:
						'There are two ways in, and the skill is the primary one: `aos skill install` writes an agent skill bundled inside the binary to ~/.claude/skills and ~/.agents/skills, after which an agent that already has a shell simply runs the CLI — nothing listening, nothing to start, and it works over SSH into any machine that has the binary. MCP is the second path, for agents that want typed tools: `aos serve mcp` exposes every non-hidden, non-blocking command as a tool, gated by a token minted per run because loopback is not a permission. Both run the identical code path a person gets at a prompt, so what you test by hand is what the agent gets. Safety is structural: commands that need a screen are refused with a reason on a headless box, `file delete` will not touch a filesystem root or $HOME or a system directory, `serve` binds loopback, services are namespaced, and telemetry records argument counts rather than argument values. One verb set means the same thing everywhere (`pkg install` over brew/winget/scoop/choco/apt/pacman/yay/dnf). It extends without forking through JSON adapters and PATH executables, both of which become MCP tools and neither of which can shadow a built-in.',
				}),
			],
			// Long install one-liners and usage lines wrap instead of scrolling sideways.
			expressiveCode: { defaultProps: { wrap: true } },
			customCss: ['@fontsource-variable/inter', './src/styles/theme.css'],
			components: { SiteTitle: './src/components/SiteTitle.astro', Head: './src/components/Head.astro' },
			social: [
				{ icon: 'github', label: 'GitHub', href: 'https://github.com/muthuishere/aos' },
			],
			sidebar: [
				{
					label: 'Start here',
					items: [
						{ label: "What it is", slug: 'start/what-it-is' },
						{ label: "What it's not", slug: 'start/what-it-is-not' },
						{ label: "Quickstart", slug: 'start/quickstart' },
						{ label: "Installing", slug: 'start/install' },
						{ label: "The command surface", slug: 'start/command-surface' },
					],
				},
				{
					label: 'Agents',
					items: [
						{ label: "The skill", slug: 'agents/skill' },
						{ label: "MCP", slug: 'agents/mcp' },
						{ label: "Safety model", slug: 'agents/safety' },
						{ label: "Adding your own commands", slug: 'agents/extending' },
						{ label: "Observability", slug: 'agents/observability' },
					],
				},
				{
					label: 'Browser and terminal tabs',
					items: [
						{ label: "Overview", slug: 'tabs/overview' },
						{ label: "Open, type, close", slug: 'tabs/open-type-close' },
						{ label: "Read and drive a web page", slug: 'tabs/web-pages' },
						{ label: "Supported apps and fixes", slug: 'tabs/supported-apps' },
					],
				},
				{
					label: 'Browser extension',
					items: [
						{ label: "Overview", slug: 'browser-ext/overview' },
						{ label: "Set up a browser", slug: 'browser-ext/setup' },
						{ label: "Run scripts", slug: 'browser-ext/scripts' },
						{ label: "Recipes, and your own", slug: 'browser-ext/recipes' },
						{ label: "Page events", slug: 'browser-ext/events' },
						{ label: "Connection, WSL and SSH", slug: 'browser-ext/server' },
					],
				},
				{
					label: 'Asking the person',
					items: [
						{ label: "Overview (show notice)", slug: 'ask/overview' },
						{ label: "Run a program with the answer", slug: 'ask/handler' },
						{ label: "In Go", slug: 'ask/go' },
					],
				},
				{
					label: 'Waiting for things',
					items: [
						{ label: "Overview (watch)", slug: 'watch/overview' },
						{ label: "Machine events in Go", slug: 'watch/go' },
					],
				},
				{
					label: 'Drawing on screen',
					items: [
						{ label: 'Arrows & pointers', slug: 'drawing/arrows' },
						{ label: 'Text labels', slug: 'drawing/text' },
						{ label: 'Covers', slug: 'drawing/covers' },
						{ label: 'Subtitles', slug: 'drawing/subtitles' },
					],
				},
				{
					label: 'Recording',
					items: [
						{ label: "Recording a demo", slug: 'record/demo' },
						{ label: "Characters and stories", slug: 'record/characters' },
					],
				},
				{
					label: 'WSL and SSH',
					items: [
						{ label: "Overview (the host)", slug: 'host/overview' },
						{ label: "WSL", slug: 'host/wsl' },
						{ label: "SSH", slug: 'host/ssh' },
					],
				},
				{
					label: 'Environment and PATH',
					items: [
						{ label: "Environment variables", slug: 'environment/variables' },
						{ label: "PATH folders", slug: 'environment/path' },
						{ label: "Reload a terminal", slug: 'environment/reload' },
					],
				},
				{
					label: 'Servers and sharing',
					items: [
						{ label: "Headless machines", slug: 'machines/headless' },
						{ label: "Watching a machine", slug: 'machines/share-screen' },
						{ label: "Serving files", slug: 'machines/serve-files' },
					],
				},
				{
					label: 'Scenarios',
					items: [
						{
							label: 'Desktop',
							collapsed: true,
							items: [{ autogenerate: { directory: 'scenarios/desktop' } }],
						},
						{
							label: 'Guiding and recording',
							collapsed: true,
							items: [{ autogenerate: { directory: 'scenarios/guide' } }],
						},
						{
							label: 'The machine',
							collapsed: true,
							items: [{ autogenerate: { directory: 'scenarios/machine' } }],
						},
						{
							label: 'Agents',
							collapsed: true,
							items: [{ autogenerate: { directory: 'scenarios/agents' } }],
						},
					],
				},
				{
					label: 'Reference',
					items: [{ autogenerate: { directory: 'reference' } }],
				},
			],
		}),
	],
});
