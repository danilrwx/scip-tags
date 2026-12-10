" Copyright 2026 Daniil Antoshin
" SPDX-License-Identifier: Apache-2.0

let s:queries = json_decode(join(readfile($BENCH_INPUT), "\n"))
let s:results = []
let s:source = ''
for s:query in s:queries
  if s:source !=# s:query[0]
    let s:source = s:query[0]
    execute 'edit ' . fnameescape(s:source)
  else
    execute 'buffer ' . bufnr(s:source)
  endif
  call cursor(s:query[1], s:query[2])
  let s:start = reltime()
  try
    execute "normal! \<C-]>"
    let s:elapsed = reltimefloat(reltime(s:start))
    let s:target = [expand('%:p'), line('.')]
  catch /^Vim\%((\a\+)\)\=:E\%(426\|433\|434\):/
    let s:elapsed = reltimefloat(reltime(s:start))
    let s:target = []
  endtry
  call add(s:results, [s:elapsed, s:target])
endfor
let s:peak = 0
if filereadable('/proc/self/status')
  for s:line in readfile('/proc/self/status')
    if s:line =~# '^VmHWM:'
      let s:peak = str2nr(matchstr(s:line, '\d\+'))
      break
    endif
  endfor
endif
call writefile([json_encode({'jumps': s:results, 'peak_rss_kib': s:peak})], $BENCH_OUTPUT)
qa!
