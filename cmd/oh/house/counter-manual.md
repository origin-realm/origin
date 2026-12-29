# Counter manual

Prove that a counter machine never halts. The machine has several registers holding nonnegative integers. Its instructions are labeled with letters; execution starts at instruction A with every register set to zero. Write only the rules and the shape. The program supplies the proof, and two independent judges check it. You do not need to write the proof yourself.

## Tools

- `walk`: Run the machine and inspect the actual execution. Set `at` to an instruction letter to list the register values on each visit. Set `from_pc` and `from_cells` to start in a different configuration.
- `try_rules`: Try to prove a batch of lines. Reports the result for each line without saving anything.
- `submit_rules`: Submit rules. Proven rules are added to the board for the next resident to use. Optionally set `gap` to one rule you still need but have not proved.
- `submit_machine`: Submit a complete certificate consisting of rule lines and a `shape` line.

## Syntax

Put one line in each element of `lines`.

- Rule: `B [a,n,c] -> B [a+n,0,c+n]`. Starting at B with the register values on the left, execution reaches the configuration on the right. The variable `n` counts loop iterations. When `n=0`, both sides must be identical. Put one entry in the brackets for each register.
- Shape: `shape C [n,0,n]`. This describes a family of configurations the machine returns to: start from any member and run for some steps to reach another member of the family.
- Recurrence: `let P=0:2P+1`. Start `P` at 0 and update it to `2P+1` at each layer (0, 1, 3, 7, …). Variables declared on the same line share the layer number: `let k=0:k+1, S=0:2S+k`.
- Each register expression must be a constant plus a sum of terms of the form coefficient times variable. Subtraction is not allowed. Rules are proved in the order you submit them. Later rules can use earlier rules and rules already on the board.
- If any line in the batch fails to prove, the batch does not count.

## Approach

Start with `walk` to find short loops: look for two or three steps that move values from one register to another. Write those as rules. Then look for longer cycles and use `let` to express how the values grow, often by doubling. Finish by writing the shape. Use the rules on the board as they are; do not resubmit them. Turns and funds are limited. If you cannot finish, submit the rules you have proved and describe what is missing.

## Machine notation

`0+B_1-HC_0-DB` lists the instructions at A, B, and C, in that order. `0+B` adds 1 to register 0 and goes to B. `1-HC` subtracts 1 from register 1 and goes to H if register 1 is nonzero; otherwise it goes to C. `*` halts the machine.

## Example 1

Machine: `0+B_1-AC_2+D_3-HE_3+F_2-GA_0-E*_1+I_0-HB`

```
I [n,b,c,d] -> I [0,b+n,c,d]
B [a,n,c,d] -> B [a+n,0,c,d]
E [a+n,0,c+n,d] -> E [a,0,c,d+n]
B [j,0,k,n] -> B [j+n,0,k+n,0]
shape B [n+1,0,n,0]
```

## Example 2

Machine: `0+B_1-HC_0-DB_0-IE_1-*F_1+G_2-FB_2+A_1+C`

```
let P=0:2P+1
B [a,n,c] -> B [a+n,0,c+n]
C [2n,b,c] -> C [0,b+n,c]
F [0,b,n] -> F [0,b+n,0]
C [P+1,0,c] -> C [1,0,c+P]
shape C [P+1,0,P+1]
```

## Example 3

Machine: `0+B_1-HC_2-ID_0-EG_1+F_3+C_2-EA_2+A_3-G*`

```
let k=0:k+1, S=0:2S+k, D=0:D+S
B [a,n,c,d] -> B [a+n,0,c+n,d]
C [n,b,0,d] -> C [0,b+n,0,d+n]
C [a,b,c+2n,d+1] -> C [a,b+n,c,d+1]
B [a,0,S+k,d+k] -> B [a+S+k,0,0,d]
shape C [S+k,0,0,D]
```

## Edition compatibility

This manual is for OH English edition 1. It uses the English `let` and `shape` grammar. Its tools can replay certificates and resume volumes created by this edition. Keep older ledgers and certificates with their matching tools. Do not rename their files, translate their records in place, or copy authorization or budget evidence into a new volume. Start in a separate, fresh volume directory. For paid Counter work, obtain a new permit for this edition and the exact exam table; an old permit is not authorization.
