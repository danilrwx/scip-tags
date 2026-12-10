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

if exists('g:loaded_scip_tags')
  finish
endif
let g:loaded_scip_tags = 1
let s:updates = {}
let s:attached = {}

let s:dependency_targets = {}
let s:dependency_tags = {}

function! s:SearchPath(path) abort
  let directory = fnamemodify(resolve(a:path), ':h')
  return escape(directory, ' ,;') . ';'
endfunction

let s:position_epoch = 0

function! s:Generation(path) abort
  try
    let header = readfile(a:path, '', 4)
  catch /^Vim/
    return ''
  endtry
  let generation = get(header, 3, '')
  if stridx(generation, "!_TAG_SCIP_GENERATION\t") == 0
    return generation
  endif
  return printf('%d:%d', getftime(a:path), getfsize(a:path))
endfunction

function! s:ReadPositions(tags, root, source) abort
  let relative = strpart(a:source, strlen(a:root) + 1)
  if executable('scip-tags')
    let output = system('scip-tags positions -tags ' . shellescape(a:tags) .
          \ ' -root ' . shellescape(a:root) . ' -file ' . shellescape(relative))
    if v:shell_error == 0 && output =~# '^{'
      try
        let positions = json_decode(output)
        if type(positions) == type({})
          return positions
        endif
      catch /^Vim/
      endtry
    endif
  endif

  if a:root !=# fnamemodify(a:tags, ':h')
    return {}
  endif
  " Older CLI releases can still use the same per-buffer cache.
  let prefix = '__scip__:' . relative . ':'
  let previous_tags = &l:tags
  let previous_relative = &tagrelative
  try
    let &l:tags = escape(a:tags, ' ,;\')
    let &tagrelative = 1
    let entries = taglist('^' . escape(prefix, '\.^$~[]*') . '[0-9]\+:[0-9]\+$')
  finally
    let &l:tags = previous_tags
    let &tagrelative = previous_relative
  endtry

  let positions = {}
  let files = {}
  for entry in entries
    if strpart(entry.name, 0, strlen(prefix)) !=# prefix || entry.cmd !~# '^[1-9][0-9]*$'
      continue
    endif
    let bounds = split(strpart(entry.name, strlen(prefix)), ':')
    if len(bounds) != 2
      continue
    endif
    let start = str2nr(bounds[1])
    let end = str2nr(get(entry, 'end', '0'))
    let column = str2nr(get(entry, 'column', '1'))
    if start <= 0 || end <= start || column <= 0
      continue
    endif
    if !has_key(files, entry.filename)
      let files[entry.filename] = resolve(fnamemodify(entry.filename, ':p'))
    endif
    let row = bounds[0]
    if !has_key(positions, row)
      let positions[row] = []
    endif
    call add(positions[row], [start, end, get(entry, 'sourcehash', ''),
          \ files[entry.filename], str2nr(entry.cmd), column])
  endfor
  return positions
endfunction

function! s:TagsContext(source) abort
  let dir = fnamemodify(a:source, ':h')
  if has_key(s:dependency_tags, dir)
    return s:dependency_tags[dir]
  endif
  let tags = findfile('tags', s:SearchPath(a:source))
  if empty(tags)
    return {}
  endif
  let tags = fnamemodify(tags, ':p')
  return {'tags': tags, 'root': fnamemodify(tags, ':h')}
endfunction

function! s:Positions() abort
  let name = expand('%:p')
  if empty(name) || &buftype !=# ''
    return {}
  endif
  let cached = get(b:, 'scip_tags_positions', {})
  if get(cached, 'name', '') ==# name && cached.epoch == s:position_epoch
    let generation = s:Generation(cached.tags)
    if !empty(generation) && generation ==# cached.generation
      return cached.positions
    endif
  endif

  let source = resolve(name)
  let context = s:TagsContext(source)
  if empty(context) || stridx(source, context.root . '/') != 0
    unlet! b:scip_tags_positions
    return {}
  endif
  let tags = context.tags
  let generation = s:Generation(tags)
  if empty(generation)
    return {}
  endif
  let positions = s:ReadPositions(tags, context.root, source)
  if generation ==# s:Generation(tags)
    let b:scip_tags_positions = {'name': name, 'tags': tags, 'root': context.root, 'generation': generation,
          \ 'epoch': s:position_epoch, 'positions': positions}
    return positions
  endif
  " The file was replaced while Vim read it. Retry on the next jump.
  return v:null
endfunction

function! s:WaitForTags(file) abort
  for [root, update] in items(s:updates)
    if has_key(update, 'dependency_dir')
      while update.running && update.dependency_dir ==# fnamemodify(a:file, ':h') && !filereadable(root)
        sleep 10m
      endwhile
    elseif stridx(a:file, root . '/') == 0
      while get(update, 'initial', 0)
        sleep 10m
      endwhile
    endif
  endfor
endfunction

function! s:Tag(pattern, flags, info) abort
  if a:flags =~# 'i' || (a:flags !~# 'c' && get(a:info, 'user_data', '') !=# 'scip-tags')
    return v:null
  endif
  let s:dependency_targets = {}
  if !empty(s:updates)
    call s:WaitForTags(resolve(expand('%:p')))
  endif

  let positions = s:Positions()
  if positions isnot v:null && empty(positions) && &filetype ==# 'go' &&
        \ empty(get(b:, 'scip_tags_update_command', ''))
    let file = resolve(expand('%:p'))
    let root = s:CachedGoRoot(file)
    if has_key(s:attached, root) && s:attached[root] !=# file && filereadable(file)
      call s:Update(bufnr('%'), file, 0, 1)
      call s:WaitForTags(file)
      let positions = s:Positions()
    endif
  endif
  if positions is v:null
    return []
  endif
  let targets = []
  let indexed = 0
  let hash = ''
  let column = col('.')
  for [start, end, source_hash, file, row, col] in get(positions, string(line('.')), [])
    if column < start || column >= end
      continue
    endif
    let indexed = 1
    if empty(hash)
      let hash = sha256(getline('.'))[:11]
    endif
    if hash ==# source_hash && (bufloaded(file) || filereadable(file))
      let target = {'name': a:pattern, 'filename': file,
            \ 'cmd': printf('call cursor(%d, %d)|', row, col), 'user_data': 'scip-tags'}
      if index(targets, target) < 0
        call add(targets, target)
        if get(g:, 'scip_tags_cached_go', 0) && &filetype ==# 'go' && file =~# '\.go$' &&
              \ (stridx(file, b:scip_tags_positions.root . '/') != 0 ||
              \ fnamemodify(b:scip_tags_positions.tags, ':h') !=# b:scip_tags_positions.root)
          let s:dependency_targets[file] = b:scip_tags_positions
        endif
      endif
    endif
  endfor
  return indexed ? targets : v:null
endfunction

function! s:UpdateFinished(root, output, job, status, ...) abort
  let update = s:updates[a:root]
  let update.running = 0
  unlet! update.job
  if a:status == 0
    let s:position_epoch += 1
  else
    if has_key(update, 'dependency_dir') && !filereadable(a:root)
      call remove(s:dependency_tags, update.dependency_dir)
    endif
    echohl WarningMsg
    echomsg 'scip-tags: update failed in ' . get(update, 'root', a:root) . ' (exit ' . a:status . ')'
    if filereadable(a:output)
      for line in readfile(a:output, '', -3)
        echomsg line
      endfor
    endif
    echohl None
  endif
  call delete(a:output)

  if update.timer != -1
    let update.initial = 0
    return
  endif
  if update.queued
    call s:StartUpdate(a:root, -1)
  else
    let update.initial = 0
    call remove(s:updates, a:root)
  endif
endfunction

function! s:StartUpdate(root, timer) abort
  let update = s:updates[a:root]
  let update.timer = -1
  if update.running
    let update.queued = 1
    return
  endif
  let update.running = 1
  let update.queued = 0
  let output = tempname()
  let args = ['sh', '-c', "exec </dev/null >\"$1\" 2>&1\nshift\n" . update.command, 'scip-tags', output]
  let Done = function('s:UpdateFinished', [a:root, output])
  let cwd = get(update, 'root', a:root)
  try
    if has('nvim')
      let failed = jobstart(args, {'cwd': cwd, 'on_exit': Done}) <= 0
    else
      let job = job_start(args, {'cwd': cwd, 'exit_cb': Done})
      let update.job = job
      let failed = job_status(job) ==# 'fail'
    endif
  catch /^Vim/
    let failed = 1
  endtry
  if failed
    call s:UpdateFinished(a:root, output, 0, 127)
  endif
endfunction

function! s:MarkerRoot(marker) abort
  let path = substitute(fnamemodify(a:marker, ':p'), '/\+$', '', '')
  return resolve(fnamemodify(path, ':h'))
endfunction

function! s:GitRoot(search) abort
  let marker = finddir('.git', a:search)
  let worktree = findfile('.git', a:search)
  if empty(marker) || (!empty(worktree) && strlen(fnamemodify(worktree, ':p')) > strlen(fnamemodify(marker, ':p')))
    let marker = worktree
  endif
  return empty(marker) ? '' : s:MarkerRoot(marker)
endfunction

function! s:CachedGoRoot(path) abort
  if !get(g:, 'scip_tags_cached_go', 0) || empty(a:path)
    return ''
  endif
  let search = s:SearchPath(a:path)
  let git = s:GitRoot(search)
  if empty(git)
    return ''
  endif
  for name in ['go.work', 'go.mod']
    let marker = findfile(name, search)
    if !empty(marker)
      let root = s:MarkerRoot(marker)
      if root ==# git || stridx(root, git . '/') == 0
        return root
      endif
    endif
  endfor
  return ''
endfunction

function! s:Update(buffer, path, delay, ...) abort
  let command = getbufvar(a:buffer, 'scip_tags_update_command', '')
  let root = ''
  let initial = 0
  if empty(command)
    let root = s:CachedGoRoot(a:path)
    if !empty(root) && executable('scip-tags')
      let refocus = a:0 && a:1
      if (refocus || !has_key(s:attached, root)) && a:path =~# '\.go$' && filereadable(a:path)
        let s:attached[root] = resolve(a:path)
        let initial = 1
      endif
      let command = 'scip-tags update'
      if has_key(s:attached, root)
        let command .= ' -file ' . shellescape(s:attached[root]) . ' -format tags'
      endif
    else
      let command = get(g:, 'scip_tags_update_command', '')
    endif
  endif
  if empty(command) || (!has('nvim') && !has('job'))
    if a:delay == 0
      echohl WarningMsg
      echomsg empty(command) ? 'scip-tags: set g:scip_tags_update_command' : 'scip-tags: job support is required'
      echohl None
    endif
    return
  endif

  if empty(root)
    let search = s:SearchPath(a:path)
    let marker = findfile('tags', search)
    let root = empty(marker) ? s:GitRoot(search) : s:MarkerRoot(marker)
    let root = resolve(empty(root) ? getcwd() : root)
  endif
  let update = get(s:updates, root, {'timer': -1, 'running': 0, 'queued': 0})
  let s:updates[root] = update
  let update.command = command
  let update.initial = get(update, 'initial', 0) || initial
  let update.queued = 0
  if update.timer != -1
    call timer_stop(update.timer)
  endif
  if a:delay > 0
    let update.timer = timer_start(a:delay, function('s:StartUpdate', [root]))
  else
    call s:StartUpdate(root, -1)
  endif
endfunction

function! s:AttachDependency(file, from) abort
  let dir = fnamemodify(a:file, ':h')
  if has_key(s:dependency_tags, dir)
    return
  endif
  if stridx(a:file, a:from.root . '/') == 0
    if fnamemodify(a:from.tags, ':h') !=# a:from.root
      let s:dependency_tags[dir] = {'root': a:from.root, 'tags': a:from.tags}
    endif
    return
  endif

  let marker = findfile('go.mod', s:SearchPath(a:file))
  if empty(marker)
    return
  endif
  let root = s:MarkerRoot(marker)
  let state = empty($XDG_STATE_HOME) ? expand('~/.local/state') : $XDG_STATE_HOME
  let cache = state . '/scip-tags/navigation'
  call mkdir(cache, 'p', 0700)
  let tags = cache . '/' . sha256(dir) . '.tags'
  let environment = 'GOWORK=off GOPROXY=off '
  let toolchain = fnamemodify(root, ':h')
  if fnamemodify(root, ':t') ==# 'src' && executable(toolchain . '/bin/go') &&
        \ filereadable(toolchain . '/VERSION')
    let environment .= 'GOTOOLCHAIN=local GOROOT=' . shellescape(toolchain) .
          \ ' PATH=' . shellescape(toolchain . '/bin:' . $PATH) . ' '
  endif
  let s:dependency_tags[dir] = {'root': root, 'tags': tags}
  let s:updates[tags] = {'root': root, 'dependency_dir': dir, 'running': 0,
        \ 'command': environment . 'scip-tags update -format tags -file ' . shellescape(a:file) .
        \ ' -output ' . shellescape(tags)}
  call s:StartUpdate(tags, -1)
endfunction

function! s:Attach(buffer, path) abort
  if !get(g:, 'scip_tags_cached_go', 0) || getbufvar(a:buffer, '&buftype') !=# '' ||
        \ !filereadable(a:path) || !executable('scip-tags') ||
        \ !empty(getbufvar(a:buffer, 'scip_tags_update_command', '')) ||
        \ (!has('nvim') && !has('job'))
    return
  endif
  let file = resolve(a:path)
  if has_key(s:dependency_targets, file)
    call s:AttachDependency(file, remove(s:dependency_targets, file))
    if has_key(s:dependency_tags, fnamemodify(file, ':h'))
      return
    endif
  endif
  let root = s:CachedGoRoot(a:path)
  if !empty(root) && !has_key(s:attached, root)
    call s:Update(a:buffer, a:path, 0)
  endif
endfunction

function! s:AutoUpdate(buffer, path) abort
  if exists('*timer_start') && getbufvar(a:buffer, '&buftype') ==# '' &&
        \ getbufvar(a:buffer, 'scip_tags_auto_update', get(g:, 'scip_tags_auto_update', 0))
    call s:Update(a:buffer, a:path, 1500)
  endif
endfunction

function! s:ReferencesFinished(root, title, output, errors, job, status, ...) abort
  unlet! s:references_job
  try
    if a:status != 0
      echohl WarningMsg
      echomsg filereadable(a:errors) ? join(readfile(a:errors, '', -3), ' ') : 'scip-tags: cannot search references'
      echohl None
      return
    endif
    let refs = json_decode(join(readfile(a:output), "\n"))
    let items = map(refs, {_, ref -> {'filename': a:root . '/' . ref.path,
          \ 'lnum': ref.line, 'col': ref.column, 'text': ref.text}})
    call setqflist([], ' ', {'title': 'SCIP references: ' . a:title, 'items': items})
    if empty(items)
      echomsg 'scip-tags: no indexed references'
    else
      copen
    endif
  finally
    call delete(a:output)
    call delete(a:errors)
  endtry
endfunction

function! s:References() abort
  if exists('s:references_job')
    echomsg 'scip-tags: reference search already running'
    return
  endif
  let source = resolve(expand('%:p'))
  let context = s:TagsContext(source)
  if empty(context) || !filereadable(context.tags) || !executable('scip-tags')
    echomsg 'scip-tags: references need a tags file and the scip-tags CLI'
    return
  endif
  let root = context.root
  let file = strpart(source, strlen(root) + 1)
  let output = tempname()
  let errors = tempname()
  let args = ['sh', '-c', 'out=$1; err=$2; shift 2; exec "$@" </dev/null >"$out" 2>"$err"',
        \ 'scip-tags', output, errors, 'scip-tags', 'refs', '-tags', context.tags, '-root', root, '-file', file,
        \ '-line', string(line('.')), '-column', string(col('.')), '-sourcehash', sha256(getline('.'))[:11]]
  let Done = function('s:ReferencesFinished', [root, expand('<cword>'), output, errors])
  try
    if has('nvim')
      let s:references_job = jobstart(args, {'cwd': root, 'on_exit': Done})
      let failed = s:references_job <= 0
    else
      let s:references_job = job_start(args, {'cwd': root, 'exit_cb': Done})
      let failed = job_status(s:references_job) ==# 'fail'
    endif
  catch /^Vim/
    let failed = 1
  endtry
  if failed
    call s:ReferencesFinished(root, '', output, errors, 0, 127)
  endif
endfunction

if empty(&g:tagfunc)
  let &g:tagfunc = expand('<SID>') . 'Tag'
  if empty(&l:tagfunc)
    let &l:tagfunc = &g:tagfunc
  endif
endif

command! -count=1 ScipTagsDefinition execute 'normal! ' . <count> . "\<C-]>"
nnoremap <silent> <Plug>(ScipTagsDefinition) <C-]>
nnoremap <silent> <Plug>(ScipTagsSelect) g<C-]>

command! CodeIndexDefinition ScipTagsDefinition
nmap <Plug>(CodeIndexDefinition) <Plug>(ScipTagsDefinition)

command! ScipTagsUpdate call s:Update(bufnr('%'), expand('%:p'), 0)
command! ScipTagsReferences call s:References()

augroup scip_tags_update
  autocmd!
  autocmd BufEnter *.go call s:Attach(bufnr('%'), expand('%:p'))
  autocmd BufWritePost * call s:AutoUpdate(str2nr(expand('<abuf>')), expand('<afile>:p'))
augroup END
