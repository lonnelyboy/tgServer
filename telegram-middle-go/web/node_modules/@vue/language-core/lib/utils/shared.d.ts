import type * as CompilerDOM from '@vue/compiler-dom';
import type * as ts from 'typescript';
import type { IRTemplate, TextRange } from '../types';
export { hyphenate as hyphenateTag } from '@vue/shared';
export declare function hyphenateAttr(str: string): string;
export declare function normalizeAttributeValue(node: CompilerDOM.TextNode): readonly [string, number];
/**
 * The offsets in the content of `template` of the tag of `node` where the source writes it: of its start tag, and of
 * its end tag if it has one. None when the source does not write the tag, as the `div` that Pug adds to `.foo`.
 */
export declare function getElementTagOffsets(node: CompilerDOM.ElementNode, template: IRTemplate): [] | [number] | [number, number];
/**
 * The offsets of the tag of `node`, an element whose tag the source always writes: a component, a `<template>` or a
 * `<slot>`. Throws when the source does not write it.
 */
export declare function getWrittenTagOffsets(node: CompilerDOM.ElementNode, template: IRTemplate): [number] | [number, number];
export declare function getStartEnd<T extends ts.Node>(ts: typeof import('typescript'), node: T, ast: ts.SourceFile): TextRange<T>;
export declare function getNodeText(ts: typeof import('typescript'), node: ts.Node, ast: ts.SourceFile): string;
