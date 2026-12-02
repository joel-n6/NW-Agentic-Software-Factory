import json
from pathlib import Path
import os
import subprocess
import sys

directory = Path(sys.argv[1]).resolve()
binary = sys.argv[2]
os.umask(0o077)
directory.mkdir(mode=0o700)
def cmd(*command):
    return subprocess.check_output(command, text=True, env={
        'PATH': '/usr/bin:/bin', 'GIT_CONFIG_GLOBAL': '/dev/null',
        'GIT_CONFIG_NOSYSTEM': '1', 'HOME': str(directory),
    }).strip()
def add_file(base, name, text):
    p = base / name
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_text(text)
def fixture_repo(repo, skill_root, role=False):
    repo.mkdir()
    cmd('git','-C',str(repo),'init','--object-format=sha256','-q')
    add_file(repo, skill_root + '/review/SKILL.md',
        '---\nname: review\ndescription: ' + repo.name + ' approved test skill.\n---\nSynthetic review instructions.\n')
    if role:
        add_file(repo, 'profiles/roles/builder.json', json.dumps({
            'schema_version': 1, 'id': 'builder',
            'instructions': 'Follow the synthetic F21_ROLE_FOR_TEST instructions.',
            'worktree_access': 'candidate-write',
        }))
    cmd('git','-C',str(repo),'add','.')
    cmd('git','-C',str(repo),'-c','user.name=Fixture','-c','user.email=fixture@example.invalid','commit','-qm','Synthetic profile fixture')
    return cmd('git','-C',str(repo),'rev-parse','HEAD')
factory, project = directory / 'factory', directory / 'project'
factory_scope = dict(project_id='factory-test',repository_id='factory',source_id='fixture')
project_scope = dict(project_id='project-test',repository_id='project',source_id='fixture')
def pin(scope, repo, revision):
    return dict(scope=scope,repository_path=str(repo),revision=revision,skills=['review'])
config = {
    'schema_version':1,
    'context': {
        'schema_version':1, 'subject':project_scope, 'role':'builder',
        'factory':pin(factory_scope, factory, fixture_repo(factory,'skills/factory',True)),
        'repositories':[pin(project_scope, project, fixture_repo(project,'.factory/skills'))],
    },
    'profile': {
        'schema_version':1, 'profile_revision':1,
        'launch': {'scope':project_scope, 'run':{'workflow_id':'fixture','run_id':'fixture'},
                   'step_id':'build','attempt_id':'one','launch_id':'native-profile'},
        'harness_version':'0.173.0','harness_sha256':'873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a',
        'policy_sha256':'a'*64,'model':'gpt-6.2-sol','model_route':'openai-responses-http','mcp_route':'disabled',
        'required_capabilities':['model-http','scoped-skills','role-instructions','ambient-masks','mcp-disabled'],
    },
}
add_file(directory, 'config.json', json.dumps(config))
add_file(directory, 'request.json', '{"schema_version":1}')
out = directory / 'out'
out.mkdir()
manifest = cmd(binary,'profile','--config',str(directory/'config.json'),'--request',str(directory/'request.json'),'--out',str(out))
print(out / json.loads(manifest)['directory'])
