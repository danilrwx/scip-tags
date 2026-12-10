" Copyright 2026 Daniil Antoshin
"
" Licensed under the Apache License, Version 2.0 (the "License");
" you may not use this file except in compliance with the License.
" You may obtain a copy of the License at
"
"     http://www.apache.org/licenses/LICENSE-2.0
"
" Unless required by applicable law or agreed to in writing, software
" distributed under the License is distributed on an "AS IS" BASIS,
" WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
" See the License for the specific language governing permissions and

source vim/scip-tags.vim

let s:root = tempname() . ' project'
call mkdir(s:root . '/.git', 'p')
call mkdir(s:root . '/src')
let s:log = s:root . '/runs'
let g:scip_tags_update_command = 'mkdir running || { touch overlap; exit 1; }; '
      \ . 'pwd >> runs; sleep 0.3; rmdir running; touch tags'

function! s:AwaitRuns(count) abort
  for attempt in range(150)
    if filereadable(s:log) && len(readfile(s:log)) >= a:count &&
          \ !isdirectory(s:root . '/running')
      return
    endif
    sleep 20m
  endfor
endfunction

try
  execute 'edit ' . fnameescape(s:root . '/src/main.go')
  call setline(1, 'package main')
  write
  sleep 1650m
  call assert_false(filereadable(s:log), 'automatic refresh starts disabled')

  ScipTagsUpdate
  call s:AwaitRuns(1)
  call assert_equal([resolve(s:root)], readfile(s:log), 'manual refresh runs from the project root')

  let g:scip_tags_auto_update = 1
  write
  sleep 100m
  write
  call s:AwaitRuns(2)
  sleep 350m
  call assert_equal(2, len(readfile(s:log)), 'consecutive saves start one refresh')

  ScipTagsUpdate
  ScipTagsUpdate
  call s:AwaitRuns(4)
  call assert_equal(4, len(readfile(s:log)), 'requests during a job start one follow-up')
  call assert_false(filereadable(s:root . '/overlap'), 'updates for a project are serialized')

  call writefile(['previous tags'], s:root . '/tags')
  let b:scip_tags_update_command = 'echo failing-updater >&2; exit 17'
  ScipTagsUpdate
  for attempt in range(150)
    if execute('messages') =~# 'failing-updater'
      break
    endif
    sleep 20m
  endfor
  call assert_match('failing-updater', execute('messages'))
  call assert_equal(['previous tags'], readfile(s:root . '/tags'))

  let g:scip_tags_cached_go = 1
  let g:scip_tags_auto_update = 0
  let s:focus = s:root . '/worktree'
  let s:first = s:focus . '/src/first file.go'
  let s:second = s:focus . '/other/second.go'
  call mkdir(s:focus . '/src', 'p')
  call mkdir(s:focus . '/other')
  call writefile(['gitdir: ../.git/worktrees/test'], s:focus . '/.git')
  call writefile(['module example.com/focus'], s:focus . '/go.mod')
  call writefile(['package focus'], s:first)
  call writefile(['package focus'], s:second)
  call writefile(["focus\tsrc/first file.go\t1"], s:focus . '/tags')
  call writefile(['#!/bin/sh',
        \ 'test "$1" = update || exit 1',
        \ 'sleep 0.2',
        \ 'target=other/second.go',
        \ 'if [ "$3" = "$PWD/other/second.go" ]; then target="src/first file.go"; fi',
        \ 'printf "focus\t%s\t1\n" "$target" > tags.new && mv tags.new tags',
        \ 'printf "%s\n" "$PWD" "$@" >> runs'], s:root . '/scip-tags')
  call setfperm(s:root . '/scip-tags', 'rwx------')
  let $PATH = s:root . ':' . $PATH
  let s:log = s:focus . '/runs'

  execute 'edit ' . fnameescape(s:first)
  call assert_equal(s:first, expand('%:p'), 'the source opens while indexing runs')
  call assert_false(filereadable(s:log))
  let &l:tags = escape(s:focus . '/tags', ' ,\')
  call cursor(1, 10)
  execute "normal! \<C-]>"
  call assert_equal(s:second, expand('%:p'), 'the first jump waits for the update')
  call assert_true(filereadable(s:log))
  execute "normal! \<C-T>"
  call assert_equal(s:first, expand('%:p'))
  execute 'edit ' . fnameescape(s:second)
  let s:argv = [s:focus, 'update', '-file', s:first, '-format', 'tags']
  call s:AwaitRuns(len(s:argv))
  call assert_equal(s:argv, readfile(s:log), 'only the first file selects the scope')
  ScipTagsUpdate
  call s:AwaitRuns(2 * len(s:argv))
  call assert_equal(s:argv + s:argv, readfile(s:log), 'manual refresh retains the scope')
  setfiletype go
  let &l:tags = escape(s:focus . '/tags', ' ,\')
  call cursor(1, 10)
  execute "normal! \<C-]>"
  call assert_equal(s:first, expand('%:p'), 'a jump from an unindexed file waits for the new scope')
  let s:new_argv = [s:focus, 'update', '-file', s:second, '-format', 'tags']
  call assert_equal(s:argv + s:argv + s:new_argv, readfile(s:log))

finally
  call delete(s:root, 'rf')
endtry

if !empty(v:errors)
  for failure in v:errors
    echomsg failure
  endfor
  cquit
endif
qa!
