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
" limitations under the License.

source vim/scip-tags.vim

let s:root = tempname() . ' project'
let s:source = s:root . '/calls.go'
let s:alpha = s:root . '/alpha.go'
let s:bravo = s:root . '/bravo.go'
let s:tags = s:root . '/tags'
let s:text = 'fn(); Plain();'
let s:selector = 'object.Plain'
let s:hash = sha256(s:text)[:11]

function! s:WriteTags(file, generation, targets) abort
  let lines = ["!_TAG_FILE_FORMAT\t2\t/extended format/",
        \ "!_TAG_FILE_SORTED\t1\t/bytewise sorted/",
        \ "!_TAG_PROGRAM_NAME\tscip-tags\t//",
        \ "!_TAG_SCIP_GENERATION\t" . a:generation . "\t//",
        \ "Plain\talpha.go\t1;\""]
  for target in a:targets
    call add(lines, "__scip__:calls.go:1:1\t" . target . "\t2;\"\tcolumn:3\tend:3\tsourcehash:" . s:hash)
  endfor
  call add(lines, "__scip__:calls.go:2:8\talpha.go\t1;\"\tcolumn:1\tend:13\tsourcehash:" . sha256(s:selector)[:11])
  call add(lines, "fn\talpha.go\t1;\"")
  call writefile(lines, a:file)
endfunction

function! s:Return() abort
  execute "normal! \<C-T>"
  call assert_equal(s:source, expand('%:p'))
  call assert_equal([1, 2], [line('.'), col('.')])
endfunction

try
  call mkdir(s:root)
  call writefile([s:text, s:selector], s:source)
  call writefile(['Plain', '  fn'], s:alpha)
  call writefile(['', '  fn'], s:bravo)
  call s:WriteTags(s:tags, 'AAAA', ['alpha.go', 'bravo.go'])
  let &tags = escape(s:tags, ' ,\')
  execute 'edit ' . fnameescape(s:source)
  call assert_match('Tag$', &tagfunc)
  call assert_equal('', maparg('<C-]>'))
  call assert_equal('', maparg('g<C-]>'))

  call cursor(1, 2)
  execute "normal! \<C-]>"
  call assert_equal(s:alpha, expand('%:p'))
  call assert_equal([2, 3], [line('.'), col('.')])
  call s:Return()

  execute "normal! 2\<C-]>"
  call assert_equal(s:bravo, expand('%:p'))
  call s:Return()

  call feedkeys("g\<C-]>2\<CR>", 'xt')
  call assert_equal(s:bravo, expand('%:p'), 'select from several indexed definitions')
  call s:Return()

  call cursor(1, 7)
  execute "normal! \<C-]>"
  call assert_equal(s:alpha, expand('%:p'))
  call assert_equal(1, line('.'), 'ordinary tag fallback')

  execute 'buffer ' . bufnr(s:source)
  call cursor(1, 2)
  call s:WriteTags(s:tags, 'BBBB', ['alpha.go'])
  execute "normal! \<C-]>"
  call assert_equal(s:alpha, expand('%:p'))
  call s:Return()

  call s:WriteTags(s:tags . '.new', 'CCCC', ['bravo.go'])
  call system('touch -r ' . shellescape(s:tags) . ' ' . shellescape(s:tags . '.new'))
  call assert_equal(0, v:shell_error)
  call assert_equal(getftime(s:tags), getftime(s:tags . '.new'))
  call assert_equal(getfsize(s:tags), getfsize(s:tags . '.new'))
  call rename(s:tags . '.new', s:tags)
  execute "normal! \<C-]>"
  call assert_equal(s:bravo, expand('%:p'), 'a replaced tags file invalidates the cache')
  call s:Return()

  call setline(1, s:text . ' ')
  try
    execute "normal! \<C-]>"
    call assert_report('a stale position must stop the jump')
  catch /E426:/
  endtry
  call assert_equal(s:source, expand('%:p'))

  set completeopt=menuone,noselect,noinsert
  call cursor(2, 1)
  call feedkeys("Cobject.Pla\<C-X>\<C-]>\<C-N>\<Esc>", 'xt')
  call assert_equal(s:selector, getline(2), 'tag completion uses the typed prefix inside an indexed range')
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
