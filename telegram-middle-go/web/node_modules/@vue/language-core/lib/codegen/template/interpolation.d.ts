import type { Code, IRBlock, VueCodeInformation, VueCompilerOptions } from '../../types';
import type { TemplateCodegenContext } from './context';
/**
 * The code of the expression `code` at `start` of `block`. The ranges of `omit` (offsets in `code`, sorted and
 * disjoint) generate no code; the references inside them are skipped.
 */
export declare function generateInterpolation(options: IdentifierOptions & {
    typescript: typeof import('typescript');
}, ctx: TemplateCodegenContext, block: IRBlock, features: VueCodeInformation, code: string, start: number, prefix?: string, suffix?: string, inNarrowing?: boolean, omit?: readonly (readonly [start: number, end: number])[]): Generator<Code>;
interface IdentifierOptions {
    setupRefs: Set<string>;
    setupConsts: Set<string>;
    setupBindings: Set<string>;
    dotValueBindings: Set<string>;
    vueCompilerOptions: VueCompilerOptions;
    scriptLang: string;
}
export declare function generateIdentifier(options: IdentifierOptions, ctx: TemplateCodegenContext, codes: Iterable<Code>, name: string, source: string, start: number, end: number, isNarrowing?: boolean, inTypeQuery?: boolean, isNewOperand?: boolean): Generator<Code>;
export {};
