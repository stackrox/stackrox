// Fails when a JavaScript or TypeScript file resolves to an ESLint config with no rules turned on.
// For example, ESLint's default config matches *.mjs and *.cjs files, so a file renamed to *.mjs
// that no `files` glob in eslint.config.mjs matches is linted with zero rules and never fails.
//
// Files in `ignores` of eslint.config.mjs and files ignored by git are skipped.

import { execFileSync } from 'node:child_process';
import path from 'node:path';

import { ESLint } from 'eslint';

const configFile = 'eslint.config.mjs';
const extensions = ['js', 'jsx', 'ts', 'tsx', 'mjs', 'cjs', 'mts', 'cts'];
const filesGlob = `**/*.{${extensions.join(',')}}`;

process.chdir(path.join(import.meta.dirname, '..'));

const files = execFileSync(
    'git',
    [
        'ls-files',
        '-z',
        '--cached',
        '--others',
        '--exclude-standard',
        '--deduplicate',
        '--',
        ...extensions.map((extension) => `*.${extension}`),
    ],
    { encoding: 'utf8' }
)
    .split('\0')
    .filter(Boolean)
    .sort();

const eslint = new ESLint();
// A config object that matches every file adds no rules, but tells ignored files apart from
// files that no `files` glob matches, because ESLint returns no config for both of them.
const eslintMatchingAll = new ESLint({ overrideConfig: { files: [filesGlob] } });

function isRuleOn(ruleEntry) {
    const severity = Array.isArray(ruleEntry) ? ruleEntry[0] : ruleEntry;
    return severity !== 0 && severity !== 'off';
}

async function isUnlinted(file) {
    const config = await eslint.calculateConfigForFile(file);
    if (config) {
        return !Object.values(config.rules ?? {}).some(isRuleOn);
    }
    return !(await eslintMatchingAll.isPathIgnored(file));
}

const results = await Promise.all(files.map(isUnlinted));
const unlinted = files.filter((_file, index) => results[index]);

if (unlinted.length !== 0) {
    console.log(
        `ESLint has no rules for these files. Add the extension or path to the matching files glob in ${configFile}, or to its ignores if a file should not be linted:`
    );
    console.log(unlinted.join('\n'));
    process.exit(1);
}
