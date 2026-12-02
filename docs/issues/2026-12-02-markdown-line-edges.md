# Markdown line edges and sparse tables

> Status: RESOLVED in the renderer.

A long numbered item beginning with **LBank:** and containing Persian text and
`BTC/USDT` exposed a row-wide rendering defect. When a period followed text
that exactly filled the row, the ANSI wrapper buffered the period but did not
wrap before flushing it. A 148-cell content box received 149 cells. The
paragraph no longer fit, so its Persian letters were painted in logical order
without their joined forms. The fix is at the line breaker, not in the font
or the bidi algorithm. The ANSI output and the source ranges take the same
break. `TestMarkdownListWrapsPunctuationWithoutLosingJoinedLetters` checks
physical glyphs in the chat after resizing.

Even with the letters joined, the first Latin label put this Persian list's
markers on the left. Markdown now estimates the paragraph base from its prose
before wrapping. `TestMarkdownReadingEdgeUsesProseInsteadOfLeadingBrand`
checks the list's reading edge and copies the original Latin label. The same
fixture checks an English sentence starting with Hebrew and a fenced code block.

A separate defect affected tables in chat and Markdown files. In a three-column
78-cell preview, two short entries in the last column drove its median width
to one cell, even though its third entry was a sentence. Margins consumed the
remaining cell. Crude now asks the table layout to share available text cells
among the columns that need them, after accounting for borders and frames.
`TestSparseTableColumnKeepsWholeWordsAfterReflow` checks the complete final
column at three widths. Fixed-width terminals still must split words longer
than the space available. See [bidi layout](../reference/bidi.md).
