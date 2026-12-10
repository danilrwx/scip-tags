" Copyright 2026 Daniil Antoshin
" SPDX-License-Identifier: Apache-2.0

set nomore noswapfile
let &tags = escape($BENCH_TAGS, ' ,\')
if !empty($BENCH_PLUGIN)
  execute 'source ' . fnameescape($BENCH_PLUGIN)
endif

function! s:Jump(query) abort
  execute 'buffer ' . s:buffers[a:query[0]]
  call cursor(a:query[1], a:query[2])
  let start = reltime()
  try
    execute (empty($BENCH_PLUGIN) ? 'normal! ' : 'normal ') . "\<C-]>"
    let elapsed = reltimefloat(reltime(start))
    let destination = [expand('%:p'), line('.')]
  catch /^Vim\%((\a\+)\)\=:E\%(426\|433\|434\):/
    let elapsed = reltimefloat(reltime(start))
    let destination = []
  endtry
  return [elapsed, destination]
endfunction

let s:queries = json_decode(join(readfile($BENCH_INPUT), "\n"))
let s:buffers = {}
let s:warmup = {}
for s:query in s:queries
  for s:path in [s:query[0], s:query[3]]
    if !has_key(s:buffers, s:path)
      let s:buffers[s:path] = bufadd(s:path)
      call bufload(s:buffers[s:path])
    endif
  endfor
  if !has_key(s:warmup, s:query[0])
    let s:warmup[s:query[0]] = s:query
  endif
endfor
let s:results = []
for s:query in s:queries
  if has_key(s:warmup, s:query[0])
    call s:Jump(remove(s:warmup, s:query[0]))
  endif
  call add(s:results, s:Jump(s:query))
endfor
call writefile([json_encode(s:results)], $BENCH_OUTPUT)
qa!
