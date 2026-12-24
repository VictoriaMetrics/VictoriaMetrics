# vmui development

A short guide to running and checking `vmui` locally. For building `vmui` with Docker, embedding it into VictoriaMetrics
and configuring it, see the [vmui README](https://github.com/VictoriaMetrics/VictoriaMetrics/blob/master/app/vmui/README.md).

`vmui` is built with [Preact](https://preactjs.com/), TypeScript and [Vite](https://vite.dev/).

## Prerequisites

Install [Node.js](https://nodejs.org/) 22.22.2 or newer in the 22.x line, 24.15.0 or newer in the 24.x line, or 26 and newer.

Then install the dependencies from this directory (`app/vmui/packages/vmui`):

```sh
npm ci
```

Run all the commands below from this directory too.

## Running locally

Both commands start the Vite development server at [http://localhost:3000](http://localhost:3000)
and update the page when you edit the sources.

### With a custom backend

```sh
npm start
```

Then open `Settings` in the UI and set `Server URL` to the backend to query,
for example `http://localhost:8428/prometheus` for a local single-node VictoriaMetrics.

### With the public playground

```sh
npm run start:playground
```

This proxies queries to [play.victoriametrics.com](https://play.victoriametrics.com/), so no local backend is needed.
Only requests under `/prometheus/` are proxied, so open `Settings` in the UI and set `Server URL` to
`http://localhost:3000/prometheus`.

## Available scripts

| Command             | Description                                                          |
|:--------------------|:---------------------------------------------------------------------|
| `npm test`          | Run the tests once.                                                  |
| `npm run test:dev`  | Run the tests in watch mode.                                         |
| `npm run lint`      | Check the sources with ESLint.                                       |
| `npm run lint:fix`  | Check the sources with ESLint and fix what can be fixed automatically. |
| `npm run typecheck` | Check the types with the TypeScript compiler.                        |
| `npm run build`     | Build the static files into the `build` directory.                   |
| `npm run preview`   | Serve the result of `npm run build` locally.                         |

Run `npm run precommit` before opening a pull request. It runs the linter, the type check and the tests.
