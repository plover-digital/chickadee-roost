#!/usr/bin/env python3
"""Verify an operator-approved beta request and prepare shared-scope config.

No service is restarted here. Review/validate output, drain the controller, then
install it. Neither user tokens nor App tokens are written or printed.
"""
import argparse, copy, importlib.util, json, os, pathlib, re, time, urllib.request

spec=importlib.util.spec_from_file_location('setup_app',pathlib.Path(__file__).with_name('setup-app.py'))
setup=importlib.util.module_from_spec(spec);spec.loader.exec_module(setup)

def installation_repositories(api, token):
    """Stream validated pages. Exhaustion of a work budget is never revocation."""
    deadline = time.monotonic() + 45
    remaining = 64 << 20
    seen = set()
    total = None
    page = 1
    while True:
        listing = api('/installation/repositories?per_page=100&page='+str(page), token=token)
        remaining -= len(json.dumps(listing, separators=(',', ':')).encode())
        if remaining < 0 or time.monotonic() > deadline:
            raise RuntimeError('repository discovery exceeded time or data budget')
        rows = listing['repositories']
        count = listing.get('total_count')
        if type(count) is not int or count < 0 or (page > 1 and total != count):
            raise ValueError('invalid repository count')
        total = count
        if not isinstance(rows, list) or len(rows) != min(100, total-len(seen)):
            raise ValueError('incomplete repository page')
        for row in rows:
            rid = row['id']
            if type(rid) is not int or rid <= 0 or rid in seen:
                raise ValueError('invalid repository identity')
            seen.add(rid)
        yield from rows
        if len(seen) == total:
            return
        page += 1

def requested_profiles(c, request, profile_catalog=None):
    template=profile_catalog or c.get('profiles') or c['scopes']['primary']['profiles']
    queues=request.get('queues',['chickadee'])
    if not isinstance(queues,list) or len(queues)>len(template) or any(not isinstance(q,str) or q not in template for q in queues):
        raise ValueError('requested queue is not in the host profile catalog')
    selected=['chickadee']+list(dict.fromkeys(q for q in queues if q!='chickadee'))
    profiles={q:copy.deepcopy(template[q]) for q in selected}
    maximum=request.get('max_vms',1)
    if type(maximum)!=int or maximum<1 or maximum>c['limits']['max_vms']:raise ValueError('invalid scope concurrency limit')
    for profile in profiles.values():
        profile['warm_pool']=0
        profile['max_vms']=min(profile['max_vms'],maximum)
    return profiles

def proposed(c, request, installation, repo, group_id, profile_catalog=None):
    profiles=requested_profiles(c,request,profile_catalog)
    maximum=request.get('max_vms',1)
    if type(maximum)!=int or maximum<1 or maximum>c['limits']['max_vms']:raise ValueError('invalid scope concurrency limit')
    if installation['account']['id']!=request['account']['id'] or installation['account']['type']!=request['account']['type']:
        raise ValueError('installation account mismatch')
    if repo['id']!=request['repository']['id'] or repo['full_name']!=request['repository']['full_name']:
        raise ValueError('repository identity mismatch')
    result=copy.deepcopy(c)
    if not result.get('scopes'):
        primary_profiles=result.pop('profiles')
        result['scopes']={'primary':{'github_url':result.pop('github_url'),'app_installation_id':result.pop('app_installation_id'),'runner_group_id':result.pop('runner_group_id'),'profiles':primary_profiles}}
    url='https://github.com/'+(installation['account']['login'] if installation['account']['type']=='Organization' else repo['full_name'])
    for scope in result['scopes'].values():
        if scope['github_url'].lower().rstrip('/')==url.lower():
            if scope['app_installation_id']!=installation['id'] or scope['runner_group_id']!=group_id:raise ValueError('existing scope identity changed')
            for label,profile in profiles.items():scope['profiles'].setdefault(label,profile)
            return result
    result['scopes'][('org-' if installation['account']['type']=='Organization' else 'repo-')+str(installation['account']['id'] if installation['account']['type']=='Organization' else repo['id'])]={'github_url':url,'app_installation_id':installation['id'],'runner_group_id':group_id,'profiles':profiles,'max_vms':request.get('max_vms',1)}
    return result

def validate_installation_identity(installation, request):
    account=installation['account'];expected=request['account']
    identities=(installation.get('id'),request.get('installation_id'),account.get('id'),expected.get('id'),request.get('user',{}).get('id'))
    if any(type(value)!=int or value<=0 for value in identities):raise ValueError('invalid immutable installation/account/user identity')
    if installation.get('id')!=request['installation_id'] or account['id']!=expected['id'] or account['type']!=expected['type']:
        raise ValueError('installation account identity changed')
    if account['type']=='User' and account['id']!=request['user']['id']:
        raise ValueError('personal admission requires the immutable repository owner')


def validate_owned_scope(scope, installation):
    if scope.get('app_installation_id')!=installation['id']:
        raise ValueError('existing scope installation changed; operator recovery required')


def current_repository_admin(request, token):
    """Metadata-read installation token; match immutable identity, not login alone."""
    user=request['user'];repo=request['repository']['full_name']
    login=user.get('login','')
    if not isinstance(login,str) or not re.fullmatch(r'[A-Za-z0-9-]{1,39}',login):return False
    if not re.fullmatch(r'[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+',repo):return False
    try:
        permission=setup.api('/repos/'+repo+'/collaborators/'+login+'/permission',token=token)
    except RuntimeError as error:
        if str(error) in ('GitHub setup API returned HTTP 404','GitHub setup API returned HTTP 403'):return False
        raise
    return permission.get('permission')=='admin' and type(permission.get('user',{}).get('id'))==int and permission['user']['id']==user['id']


def validate_repository_only_selection(selected, repository_id):
    if selected['total_count']!=1 or {r['id'] for r in selected['repositories']}!={repository_id}:
        raise ValueError('repository-only approval cannot broaden access for other selected repositories')

def organization_access(request, installation, repositories):
    policy=request.get('organization_access')
    if policy is None:return None
    if installation['account']['type']!='Organization' or not isinstance(policy,dict) or set(policy)-{'repository_selection','repository_ids','workflows'}:
        raise ValueError('invalid organization access policy')
    mode=policy.get('repository_selection');ids=policy.get('repository_ids',[]);refs=policy.get('workflows',[])
    if mode not in ('all','selected') or not isinstance(ids,list) or len(ids)>100 or not isinstance(refs,list) or len(refs)>50:
        raise ValueError('invalid organization access bounds')
    if any(type(rid)!=int or rid<=0 for rid in ids) or len(set(ids))!=len(ids) or (mode=='all' and ids) or (mode=='selected' and not ids):raise ValueError('invalid organization repositories')
    if any(type(r.get('id'))!=int or r['id']<=0 or not isinstance(r.get('full_name'),str) for r in repositories):raise ValueError('invalid installation repository identity')
    accessible={r['id']:r for r in repositories}
    if len(accessible)!=len(repositories):raise ValueError('duplicate installation repository')
    aid=installation['account']['id']
    selected=accessible.values() if mode=='all' else [accessible.get(rid) for rid in ids]
    if any(r is None or (type(r.get('owner',{}).get('id'))!=int or r['owner']['id']!=aid) for r in selected):raise ValueError('repository outside installation organization')
    if mode=='all' and installation.get('repository_selection')!='all':raise ValueError('all-repository organization access requires all-repository App installation')
    names={r['full_name'] for r in selected}
    for ref in refs:
        if not isinstance(ref,str) or len(ref)>300 or not re.fullmatch(r'[A-Za-z0-9-]+/[A-Za-z0-9_.-]+/\.github/workflows/[A-Za-z0-9_-][A-Za-z0-9_.-]{0,99}\.ya?ml@refs/(heads|tags)/[A-Za-z0-9_./-]+',ref) or '/'.join(ref.split('/')[:2]) not in names:
            raise ValueError('workflow outside selected organization repositories')
    if len(set(refs))!=len(refs):raise ValueError('duplicate workflow')
    return {'repository_selection':mode,'repository_ids':sorted(ids),'workflows':sorted(refs)}


def current_organization_owner(request, token):
    user=request['user'];account=request['account']
    if not re.fullmatch(r'[A-Za-z0-9-]{1,39}',user.get('login','')) or not re.fullmatch(r'[A-Za-z0-9-]{1,39}',account.get('login','')):return False
    try:member=setup.api('/orgs/'+account['login']+'/memberships/'+user['login'],token=token)
    except RuntimeError as error:
        if str(error) in ('GitHub setup API returned HTTP 403','GitHub setup API returned HTTP 404'):return False
        raise
    return (member.get('state')=='active' and member.get('role')=='admin'
            and type(member.get('user',{}).get('id'))==int and member['user']['id']==user['id']
            and type(member.get('organization',{}).get('id'))==int and member['organization']['id']==account['id'])


def organization_group_plan(name, policy):
    return {'name':name,'visibility':policy['repository_selection'],
            'selected_repository_ids':policy['repository_ids'], 'allows_public_repositories':True,
            'restricted_to_workflows':bool(policy['workflows']),'selected_workflows':policy['workflows']}


def apply_organization_group(base, token, name, policy, owned=None):
    plan=organization_group_plan(name,policy)
    if owned is None:
        groups=setup.api(base+'?per_page=100',token=token)
        if any(g['name']==name for g in groups['runner_groups']):raise ValueError('group already exists; recover ownership before retrying')
        group=setup.api(base,'POST',token,plan)
    else:
        path=base+'/'+str(owned['runner_group_id'])
        group=setup.api(path,token=token)
        if group.get('id')!=owned['runner_group_id'] or group.get('inherited'):raise ValueError('runner group identity or ownership changed')
        matching=all(group.get(key)==plan[key] for key in ('visibility','allows_public_repositories','restricted_to_workflows')) and set(group.get('selected_workflows') or [])==set(plan['selected_workflows'])
        if matching and policy['repository_selection']=='selected':
            listing=setup.api(path+'/repositories?per_page=100',token=token)
            matching=listing.get('total_count')==len(policy['repository_ids']) and {r['id'] for r in listing['repositories']}==set(policy['repository_ids'])
        if matching:return group
        # Selected ACL is set empty first, so a failed multi-call update cannot
        # temporarily grant workflows to repositories being removed.
        if policy['repository_selection']=='selected':
            setup.api(path,'PATCH',token,{'visibility':'selected'})
            setup.api(path+'/repositories','PUT',token,{'selected_repository_ids':[]})
        setup.api(path,'PATCH',token,{k:v for k,v in plan.items() if k not in ('name','selected_repository_ids')})
        if policy['repository_selection']=='selected':setup.api(path+'/repositories','PUT',token,{'selected_repository_ids':policy['repository_ids']})
    path=base+'/'+str(group['id'])
    actual=setup.api(path,token=token)
    for key in ('visibility','allows_public_repositories','restricted_to_workflows'):
        if actual.get(key)!=plan[key]:raise ValueError('runner group policy not acknowledged')
    if set(actual.get('selected_workflows') or [])!=set(plan['selected_workflows']):raise ValueError('runner workflow policy not acknowledged')
    if policy['repository_selection']=='selected':
        listing=setup.api(path+'/repositories?per_page=100',token=token)
        if listing.get('total_count')!=len(policy['repository_ids']) or {r['id'] for r in listing['repositories']}!=set(policy['repository_ids']):raise ValueError('runner repository policy not acknowledged')
    return actual


def runner_group_plan(name, repo, ref, repository_only=False, allow_public_repository=False):
    if allow_public_repository and not repository_only:raise ValueError('public repository flag requires repository-only approval')
    if repository_only and not repo['private'] and not allow_public_repository:
        raise ValueError('repository-only access requires the explicitly approved private repository')
    return {'name':name,'visibility':'selected','selected_repository_ids':[repo['id']],
            'allows_public_repositories':not repo['private'],
            'restricted_to_workflows':not repository_only,
            'selected_workflows':[] if repository_only else [ref]}

def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--profile-catalog',help='operator-maintained full profile template JSON, independent of enabled scopes')
    p.add_argument('--config',required=True);p.add_argument('--request',required=True);p.add_argument('--output',required=True)
    p.add_argument('--trusted-workflows',action='store_true',help='operator has reviewed beta trust and workflow policy')
    p.add_argument('--repository-only',action='store_true',help='explicit operator approval for every workflow in the one selected private organization repository')
    p.add_argument('--require-current-admin',action='store_true',help='revalidate authenticated organization requester admin rights before group mutation')
    p.add_argument('--allow-public-repository',action='store_true',help='explicit approval for the exact selected public repository, with --repository-only')
    p.add_argument('--workflow',default='.github/workflows/chickadee.yml',help='main-branch workflow allowed for org groups')
    p.add_argument('--queue',action='append',help='explicit additional queue; repeat as needed (default: chickadee only)')
    args=p.parse_args()
    if not args.trusted_workflows:raise ValueError('operator admission and trusted-workflow review required')
    if not re.fullmatch(r'\.github/workflows/[A-Za-z0-9_-]+\.ya?ml',args.workflow):raise ValueError('use one main-branch workflow file')
    c=json.load(open(args.config));request=json.load(open(args.request))
    profile_catalog=json.load(open(args.profile_catalog)) if args.profile_catalog else None
    if args.queue is not None:request['queues']=args.queue
    if not c.get('profiles') and not c.get('scopes'):raise ValueError('first migrate flat config to the image/profile catalog')
    requested_profiles(c,request,profile_catalog) # Reject unknown queues before any GitHub mutation.
    iid=request['installation_id'];rid=request['repository']['id']
    if type(iid)!=int or iid<=0 or type(rid)!=int or rid<=0:raise ValueError('invalid installation/repository ID')
    jwt=setup.app_jwt(c['app_client_id'],pathlib.Path(c['app_key_file']))
    installation=setup.api('/app/installations/'+str(iid),token=jwt)
    if installation.get('suspended_at'):raise ValueError('installation suspended')
    validate_installation_identity(installation,request)
    account=installation['account']
    if account['type'] not in ('User','Organization'):raise ValueError('unsupported account type')
    needed='organization_self_hosted_runners' if account['type']=='Organization' else 'administration'
    if installation['permissions'].get(needed)!='write':raise ValueError('runner-management permission not approved')
    permissions={needed:'write','metadata':'read'}
    if request.get('organization_access') is not None:
        if installation['permissions'].get('members') not in ('read','write'):raise ValueError('organization access requires Members read permission')
        permissions['members']='read'
    token=setup.api('/app/installations/'+str(iid)+'/access_tokens','POST',jwt,{'permissions':permissions})['token']
    repo=None;repositories=[]
    for item in installation_repositories(setup.api, token):
        if request.get('organization_access') is not None:
            repositories.append(item)
        if item['id']==rid:
            repo=item
            if request.get('organization_access') is None:break
    if repo is None:
        if request.get('organization_access') is None:raise ValueError('repository not selected for this App installation')
        repo=request['repository'] # Legacy enrollment anchor; organization policy is verified independently below.
    # Validate identities before any runner-group mutation.
    if account['id']!=request['account']['id'] or account['type']!=request['account']['type'] or repo['full_name']!=request['repository']['full_name']:
        raise ValueError('request identity no longer matches GitHub')
    if account['type']=='User' and account['id']!=request['user']['id']:
        raise ValueError('personal beta admission requires the repository owner')
    if args.allow_public_repository and not args.repository_only:raise ValueError('public repository flag requires repository-only approval')
    if args.repository_only and (account['type']!='Organization' or (not repo['private'] and not args.allow_public_repository)):
        raise ValueError('repository-only access requires an approved private organization repository')
    if args.require_current_admin and account['type']=='Organization' and request.get('organization_access') is None and not current_repository_admin(request,token):
        raise ValueError('requester must currently administer the selected repository')
    policy=organization_access(request,installation,repositories)
    if policy is not None and not current_organization_owner(request,token):raise ValueError('current organization owner required')
    group_id=1
    if account['type']=='Organization':
        org=account['login'];base='/orgs/'+org+'/actions/runner-groups'
        scopes=c.get('scopes',{})
        if not scopes:scopes={'primary':{'github_url':c['github_url'],'runner_group_id':c['runner_group_id']}}
        own=next((scope for scope in scopes.values() if scope['github_url'].lower().rstrip('/')==('https://github.com/'+org).lower()),None)
        ref=repo['full_name']+'/'+args.workflow+'@refs/heads/main'
        if own is not None:
            if own is scopes.get('primary') and policy is None:raise ValueError('customer admission cannot mutate operator primary scope')
            validate_owned_scope(own,installation)
        if policy is not None:
            group=apply_organization_group(base,token,'chickadee-'+str(installation['app_id'])+'-'+str(iid),policy,own)
        elif own is None:
            # Do not adopt/mutate an unrelated group by its name on retry.
            name='chickadee-'+str(installation['app_id'])+'-'+str(iid)
            groups=setup.api(base+'?per_page=100',token=token)
            if any(g['name']==name for g in groups['runner_groups']):raise ValueError('group already exists; recover its ownership/config before retrying')
            group=setup.api(base,'POST',token,runner_group_plan(name,repo,ref,args.repository_only,args.allow_public_repository))
        else:
            group=setup.api(base+'/'+str(own['runner_group_id']),token=token)
            if group['visibility']!='selected':raise ValueError('existing group must restrict repositories')
            if args.repository_only:
                selected=setup.api(base+'/'+str(group['id'])+'/repositories?per_page=100',token=token)
                validate_repository_only_selection(selected,rid)
                group=setup.api(base+'/'+str(group['id']),'PATCH',token,{'restricted_to_workflows':False,'selected_workflows':[],'allows_public_repositories':not repo['private']})
            else:
                if not group.get('restricted_to_workflows'):raise ValueError('existing repository-only group requires explicit repository-only policy')
                refs=set(group['selected_workflows']);refs.add(ref)
                setup.api(base+'/'+str(group['id'])+'/repositories/'+str(rid),'PUT',token)
                group=setup.api(base+'/'+str(group['id']),'PATCH',token,{'restricted_to_workflows':True,'selected_workflows':sorted(refs),'allows_public_repositories':group['allows_public_repositories'] or not repo['private']})
        group_id=group['id']
    output=proposed(c,request,installation,repo,group_id,profile_catalog)
    path=pathlib.Path(args.output)
    fd=os.open(path,os.O_CREAT|os.O_EXCL|os.O_WRONLY,0o600)
    with os.fdopen(fd,'w') as f:json.dump(output,f,indent=2);f.write('\n');f.flush();os.fsync(f.fileno())
    print('verified candidate written; run chickadee -check, review, drain, and install')

if __name__=='__main__':
    try:main()
    except Exception as e:
        # Never include token-bearing upstream objects or HTTP response bodies.
        print('admission failed: '+str(e)[:250],file=__import__('sys').stderr)
        raise SystemExit(1)
