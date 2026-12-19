import tarfile,zipfile,struct,hashlib,pathlib
root=pathlib.Path('dist');files=sorted(root.glob('relay-desktop-*-beta-unsigned.*'))
assert len(files)==6
for p in files:
 arch='arm64' if '-arm64-' in p.name else 'amd64'
 if p.suffix=='.zip':
  with zipfile.ZipFile(p) as z:
   assert z.namelist()==['relay-desktop.exe'];b=z.read('relay-desktop.exe')
  n=struct.unpack_from('<I',b,0x3c)[0];assert b[n:n+4]==b'PE\x00\x00';assert struct.unpack_from('<H',b,n+4)[0]==({'amd64':0x8664,'arm64':0xaa64}[arch]);assert struct.unpack_from('<H',b,n+24+68)[0]==2
 else:
  with tarfile.open(p) as t:
   name='Relay.app/Contents/MacOS/relay-desktop' if '-macos-' in p.name else 'relay-desktop';m=t.getmember(name);assert m.mode&0o111;b=t.extractfile(m).read()
   if '-macos-' in p.name:assert struct.unpack_from('<II',b,0)==(0xfeedfacf,{'amd64':0x1000007,'arm64':0x100000c}[arch])
   else:assert b[:4]==b'\x7fELF';assert struct.unpack_from('<H',b,18)[0]=={'amd64':62,'arm64':183}[arch];assert 'relay-desktop.desktop' in t.getnames()
 print('PASS',p.name)
with tarfile.open(root/'personal-relay.tar.gz') as t:
 names=t.getnames();assert {'go.sum', 'README.md', 'README.ru.md', 'scripts/build-server.sh'} <= set(names);assert not any('desktop' in n or n.endswith('/.env') or n=='.env' for n in names)
print('PASS server-only source bundle')
with (root/'SHA256SUMS').open('w') as out:
 for p in sorted(files+[root/'personal-relay.tar.gz']):out.write(hashlib.sha256(p.read_bytes()).hexdigest()+'  '+p.name+'\n')
print('PASS SHA256SUMS generated')
