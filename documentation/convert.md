truenas_admin@truenas[~]$ cat /tmp/pademelon-convert.txt 
### TrueNAS version
TrueNAS-25.10.8
### schema
{
  "vm.device.convert": {
    "description": "Convert between disk images and ZFS volumes. Supported disk image formats         are qcow2, qed, raw, vdi, vhdx, and vmdk. The conversion direction is determined         automatically based on file extension.",
    "cli_description": "Convert between disk images and ZFS volumes",
    "examples": {},
    "item_method": false,
    "no_auth_required": false,
    "filterable": false,
    "filterable_schema": null,
    "pass_application": false,
    "require_websocket": false,
    "job": true,
    "downloadable": false,
    "uploadable": false,
    "check_pipes": [],
    "roles": [
      "VM_DEVICE_WRITE"
    ],
    "accepts": [
      {
        "additionalProperties": false,
        "properties": {
          "source": {
            "description": "Source path for the conversion (disk image file or ZFS volume).",
            "minLength": 1,
            "title": "source",
            "type": "string",
            "_name_": "source",
            "_required_": true
          },
          "destination": {
            "description": "Destination path for the conversion (disk image file or ZFS volume).",
            "minLength": 1,
            "title": "destination",
            "type": "string",
            "_name_": "destination",
            "_required_": true
          }
        },
        "required": [
          "source",
          "destination"
        ],
        "title": "vm_convert",
        "type": "object",
        "description": "VMDeviceConvertArgs parameters.",
        "_name_": "vm_convert",
        "_required_": true,
        "_attrs_order_": [
          "source",
          "destination"
        ]
      }
    ],
    "returns": [
      {
        "description": "Whether the conversion operation was successful.",
        "title": "result",
        "type": "boolean",
        "_name_": "result",
        "_required_": true
      }
    ]
  }
}
### implementation files
=== /usr/lib/python3/dist-packages/middlewared/plugins/vm/vm_devices.py
import copy
import errno
import json
import math
import os
import re
import subprocess

import middlewared.sqlalchemy as sa
from middlewared.api import api_method
from middlewared.api.current import (
    VMDeviceBindChoicesArgs,
    VMDeviceBindChoicesResult,
    VMDeviceConvertArgs,
    VMDeviceConvertResult,
    VMDeviceCreateArgs,
    VMDeviceCreateResult,
    VMDeviceDeleteArgs,
    VMDeviceDeleteResult,
    VMDeviceDiskChoicesArgs,
    VMDeviceDiskChoicesResult,
    VMDeviceEntry,
    VMDeviceIotypeChoicesArgs,
    VMDeviceIotypeChoicesResult,
    VMDeviceNicAttachChoicesArgs,
    VMDeviceNicAttachChoicesResult,
    VMDeviceUpdateArgs,
    VMDeviceUpdateResult,
    VMDeviceVirtualSizeArgs,
    VMDeviceVirtualSizeResult,
)
from middlewared.async_validators import check_path_resides_within_volume
from middlewared.plugins.zfs.utils import has_internal_path
from middlewared.plugins.zfs_.utils import zvol_name_to_path, zvol_path_to_name
from middlewared.service import CallError, CRUDService, job, private
from middlewared.utils import run
from middlewared.service_exception import InstanceNotFound, ValidationError

from .devices.storage_devices import IOTYPE_CHOICES
from .devices import DEVICES
from .utils import ACTIVE_STATES

VALID_DISK_FORMATS = ('qcow2', 'qed', 'raw', 'vdi', 'vhdx', 'vmdk')
RE_PPTDEV_NAME = re.compile(r'([0-9]+/){2}[0-9]+')


class VMDeviceModel(sa.Model):
    __tablename__ = 'vm_device'

    id = sa.Column(sa.Integer(), primary_key=True)
    attributes = sa.Column(sa.JSON(encrypted=True))
    vm_id = sa.Column(sa.ForeignKey('vm_vm.id'), index=True)
    order = sa.Column(sa.Integer(), nullable=True)


class VMDeviceService(CRUDService):

    class Config:
        namespace = 'vm.device'
        datastore = 'vm.device'
        datastore_extend = 'vm.device.extend_device'
        cli_namespace = 'service.vm.device'
        role_prefix = 'VM_DEVICE'
        entry = VMDeviceEntry

    @private
    def run_convert_cmd(self, cmd_args, job, progress_desc):
        self.logger.info('Running command: %r', cmd_args)
        progress_pattern = re.compile(r'(\d+\.\d+)')
        try:
            with subprocess.Popen(
                cmd_args,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
            ) as process:
                stderr_data = []
                while True:
                    output = process.stdout.readline()
                    if not output and process.poll() is not None:
                        break

                    if output:
                        line = output.strip()
                        progress_match = progress_pattern.search(line)
                        if progress_match:
                            try:
                                progress_value = round(float(progress_match.group(1)))
                                job.set_progress(progress_value, progress_desc)
                            except ValueError:
                                self.logger.warning('Invalid progress value: %r', progress_match.group(1))
                        else:
                            self.logger.debug('qemu-img output: %r', line)

                remaining_stderr = process.stderr.read()
                if remaining_stderr:
                    stderr_data.append(remaining_stderr.strip())

                return_code = process.wait()
                if return_code != 0:
                    stderr_msg = '\n'.join(stderr_data) if stderr_data else 'No error details available'
                    raise CallError(f'qemu-img convert failed: {stderr_msg}', return_code)
        except (OSError, subprocess.SubprocessError) as e:
            raise CallError(f'Failed to execute qemu-img convert: {e}')

    @private
    def virtual_size_impl(self, schema: str, file_path: str) -> int:
        if not os.path.isabs(file_path):
            raise ValidationError(schema, f'{file_path!r} must be an absolute path.', errno.EINVAL)

        try:
            rv = subprocess.run(
                ['qemu-img', 'info', '--output=json', file_path],
                capture_output=True,
                text=True,
                check=True
            )
            return json.loads(rv.stdout)['virtual-size']
        except subprocess.CalledProcessError as e:
            raise ValidationError(schema, f'Failed to run command to determine virtual size: {e}')
        except KeyError:
            raise ValidationError(schema, f'Unable to determine virtual size of {file_path!r}: {rv.stdout}')
        except json.JSONDecodeError as e:
            raise ValidationError(schema, f'Failed to decode json output: {e}')

    @private
    def validate_convert_disk_image(self, dip, schema, converting_from_image_to_zvol=False):
        if not dip.startswith("/mnt/") or os.path.dirname(dip) == "/mnt":
            raise ValidationError(schema, f'{dip!r} is an invalid location', errno.EINVAL)

        st = None
        try:
            st = self.middleware.call_sync('filesystem.stat', dip)
            if converting_from_image_to_zvol:
                if st['type'] != 'FILE':
                    raise ValidationError(schema, f'{dip!r} is not a file', errno.EINVAL)

                vfs = self.middleware.call_sync('filesystem.statfs', dip)
                if has_internal_path(vfs['source']):
                    raise ValidationError(
                        schema,
                        f'{dip!r} is in a protected system path ({vfs["source"]})',
                        errno.EACCES
                    )
            else:
                # if converting from a zvol to a disk image,
                # qemu-img will create the file if it doesn't
                # exist OR it will OVERWRITE the file that exists
                raise ValidationError(
                    schema,
                    f'{dip!r} already exists and would be overwritten',
                    errno.EEXIST
                )
        except CallError as e:
            if e.errno == errno.ENOENT:
                if converting_from_image_to_zvol:
                    raise ValidationError(schema, f'{dip!r} does not exist', errno.ENOENT)
            else:
                raise e from None

        if not converting_from_image_to_zvol:
            sp = os.path.dirname(dip)
            try:
                dst = self.middleware.call_sync('filesystem.stat', os.path.dirname(sp))
                if dst['type'] != 'DIRECTORY':
                    raise ValidationError(schema, f'{sp!r} is not a directory', errno.EINVAL)

                vfs = self.middleware.call_sync('filesystem.statfs', dst['realpath'])
                if has_internal_path(vfs['source']):
                    raise ValidationError(
                        schema,
                        f'{sp!r} is in a protected system path ({vfs["source"]})',
                        errno.EACCES
                    )
            except CallError as e:
                if e.errno == errno.ENOENT:
                    raise ValidationError(schema, f'{sp!r} does not exist', errno.ENOENT)
                else:
                    raise e from None
        return st

    @private
    def validate_convert_zvol(self, zvp, schema):
        ptn = zvp.removeprefix('/dev/zvol/').replace('+', ' ')
        ntp = os.path.join('/dev/zvol', ptn.replace(' ', '+'))
        zv = self.middleware.call_sync(
            'zfs.resource.query_impl',
            {'paths': [ptn], 'properties': ['volsize']}
        )
        if not zv:
            raise ValidationError(schema, f'{ptn!r} does not exist', errno.ENOENT)
        elif zv[0]['type'] != 'VOLUME':
            raise ValidationError(schema, f'{ptn!r} is not a volume', errno.EINVAL)
        elif has_internal_path(ptn):
            raise ValidationError(schema, f'{ptn!r} is in a protected system path', errno.EACCES)
        elif not os.path.exists(ntp):
            raise ValidationError(schema, f'{ntp!r} does not exist', errno.ENOENT)

        for i in self.middleware.call_sync('vm.device.query', [['attributes.dtype', '=', 'DISK']]):
            vmzv = i['attributes'].get('path')
            if vmzv and vmzv == ntp:
                try:
                    vm = self.middleware.call_sync('vm.get_instance', i['vm'])
                    if vm['status']['state'] == 'RUNNING':
                        raise ValidationError(
                            schema,
                            f'{vmzv!r} is part of running VM. {vm["name"]!r} must be stopped first',
                            errno.EBUSY
                        )
                except InstanceNotFound:
                    pass

        return zv[0], ntp

    @api_method(
        VMDeviceVirtualSizeArgs,
        VMDeviceVirtualSizeResult,
        roles=['VM_DEVICE_READ']
    )
    def virtual_size(self, data):
        """
        Get the virtual size of a disk image using qemu-img info.

        Args:
            file_path: Absolute path to the disk image file

        Returns:
            Virtual size in bytes (int)

        Raise:
            ValidationError if any failure occurs
        """
        return self.virtual_size_impl('vm.device.virtual_size', data['path'])

    @api_method(
        VMDeviceConvertArgs,
        VMDeviceConvertResult,
        roles=['VM_DEVICE_WRITE']
    )
    @job(lock='vm.device.convert', lock_queue_size=1)
    def convert(self, job, data):
        """
        Convert between disk images and ZFS volumes. Supported disk image formats \
        are qcow2, qed, raw, vdi, vhdx, and vmdk. The conversion direction is determined \
        automatically based on file extension.
        """
        schema = 'vm.device.convert'
        # Determine conversion direction
        source_is_image = data['source'].endswith(VALID_DISK_FORMATS)
        dest_is_image = data['destination'].endswith(VALID_DISK_FORMATS)
        if (source_is_image and dest_is_image) or (not source_is_image and not dest_is_image):
            # could have provided the same value for source and destination
            # OR neither one of the fields specified are the disk image
            raise ValidationError(
                schema,
                'One path must be a disk image and the other must be a ZFS volume',
                errno.EINVAL
            )

        converting_from_image_to_zvol = False
        if source_is_image:
            schema += '.source'
            source_image = data['source']
            zvol = data['destination']
            converting_from_image_to_zvol = True
            progress_desc = "Convert to zvol progress"
        else:
            schema += '.destination'
            source_image = data['destination']
            zvol = data['source']
            progress_desc = "Convert to disk image progress"

        st = self.validate_convert_disk_image(source_image, schema, converting_from_image_to_zvol)
        zv, abs_zvolpath = self.validate_convert_zvol(zvol, schema)
        cmd_args = ['qemu-img', 'convert', '-p']
        if converting_from_image_to_zvol:
            virtual_size = self.virtual_size_impl(schema, st['realpath'])
            if virtual_size > zv['properties']['volsize']['value']:
                # always convert to next whole GB.
                vshgb = max(1, math.ceil(virtual_size / (1024 ** 3)))
                zvhgb = max(1, math.ceil(zv['properties']['volsize']['value'] / (1024 ** 3)))
                raise ValidationError(
                    schema,
                    f"{zv['name']} too small (~{zvhgb}G). Minimum size must be {vshgb}G",
                    errno.ENOSPC
                )
            cmd_args.extend(['-O', 'raw', source_image, abs_zvolpath])
        else:
            dl = data['destination'].lower()
            for fmt in VALID_DISK_FORMATS:
                if dl.endswith(f'.{fmt}'):
                    cmd_args.extend(['-f', 'raw', '-O', fmt, abs_zvolpath, source_image])
                    break
            else:
                raise ValidationError(
                    schema,
                    f'Destination must have a valid format extension: {", ".join(VALID_DISK_FORMATS)}',
                    errno.EINVAL
                )

        self.run_convert_cmd(cmd_args, job, progress_desc)
        if not converting_from_image_to_zvol and st:
            # set the user/group owner to the uid/gid of the parent directory
            chown_job = self.middleware.call_sync(
                'filesystem.chown',
                {'path': data['destination'], 'uid': st['uid'], 'gid': st['gid']}
            )
            chown_job.wait_sync(raise_error=True)

        return True

    @api_method(VMDeviceDiskChoicesArgs, VMDeviceDiskChoicesResult, roles=['VM_DEVICE_READ'])
    async def disk_choices(self):
        """
        Returns disk choices for device type "DISK".
        """
        out = {}
        zvols = await self.middleware.call(
            'zfs.dataset.unlocked_zvols_fast', [
                ['OR', [['attachment', '=', None], ['attachment.method', '=', 'vm.devices.query']]],
                ['ro', '=', False],
            ],
            {}, ['ATTACHMENT', 'RO']
        )

        for zvol in zvols:
            out[zvol['path']] = zvol['name']

        return out

    @api_method(VMDeviceIotypeChoicesArgs, VMDeviceIotypeChoicesResult, roles=['VM_DEVICE_READ'])
    async def iotype_choices(self):
        """
        IO-type choices for storage devices.
        """
        return {k: k for k in IOTYPE_CHOICES}

    @private
    async def extend_device(self, device):
        if device['vm']:
            device['vm'] = device['vm']['id']
        if not device['order']:
            if device['attributes']['dtype'] == 'CDROM':
                device['order'] = 1000
            elif device['attributes']['dtype'] in ('DISK', 'RAW'):
                device['order'] = 1001
            else:
                device['order'] = 1002
        return device

    @api_method(VMDeviceNicAttachChoicesArgs, VMDeviceNicAttachChoicesResult, roles=['VM_DEVICE_READ'])
    def nic_attach_choices(self):
        """
        Available choices for NIC Attach attribute.
        """
        return self.middleware.call_sync('interface.choices', {'exclude': ['epair', 'tap', 'vnet']})

    @api_method(VMDeviceBindChoicesArgs, VMDeviceBindChoicesResult, roles=['VM_DEVICE_READ'])
    async def bind_choices(self):
        """
        Available choices for Bind attribute.
        """
        return {
            d['address']: d['address'] for d in await self.middleware.call(
                'interface.ip_in_use', {'static': True, 'any': True, 'loopback': True}
            )
        }

    @private
    async def update_device(self, data, old=None):
        device_dtype = data['attributes']['dtype']
        if device_dtype == 'DISK':
            create_zvol = data['attributes'].pop('create_zvol', False)

            if create_zvol:
                ds_options = {
                    'name': data['attributes'].pop('zvol_name'),
                    'type': 'VOLUME',
                    'volsize': data['attributes'].pop('zvol_volsize'),
                }

                self.logger.debug(f'Creating ZVOL {ds_options["name"]} with volsize {ds_options["volsize"]}')

                zvol_blocksize = await self.middleware.call(
                    'pool.dataset.recommended_zvol_blocksize', ds_options['name'].split('/', 1)[0]
                )
                ds_options['volblocksize'] = zvol_blocksize

                await self.middleware.call('pool.dataset.create', ds_options)
        elif device_dtype == 'RAW' and (
            not data['attributes'].pop('exists', True) or (
                old and old['attributes']['size'] != data['attributes']['size']
            )
        ):
            path = data['attributes']['path']
            cp = await run(['truncate', '-s', str(data['attributes']['size']), path], check=False)
            if cp.returncode:
                raise CallError(f'Failed to create or update raw file {path}: {cp.stderr}')

        return data

    @api_method(VMDeviceCreateArgs, VMDeviceCreateResult)
    async def do_create(self, data):
        """
        Create a new device for the VM of id `vm`.

        If `attributes.dtype` is the `RAW` type and a new raw file is to be created, `attributes.exists` will be
        passed as false. This means the API handles creating the raw file and raises the appropriate exception if
        file creation fails.

        If `attributes.dtype` is of `DISK` type and a new Zvol is to be created, `attributes.create_zvol` will be
        passed as true with valid `attributes.zvol_name` and `attributes.zvol_volsize` values.
        """
        data = await self.validate_device(data, update=False)
        data = await self.update_device(data)

        id_ = await self.middleware.call(
            'datastore.insert', self._config.datastore, data
        )
        await self.__reorder_devices(id_, data['vm'], data['order'])

        return await self.get_instance(id_)

    @api_method(VMDeviceUpdateArgs, VMDeviceUpdateResult)
    async def do_update(self, id_, data):
        """
        Update a VM device of `id`.

        Pass `attributes.size` to resize a `dtype` `RAW` device. The raw file will be resized.
        """
        device = await self.get_instance(id_)
        new = copy.deepcopy(device)
        new_attrs = data.pop('attributes', {})
        new.update(data)
        new['attributes'].update(new_attrs)

        new = await self.validate_device(new, device)
        new = await self.update_device(new, device)

        await self.middleware.call('datastore.update', self._config.datastore, id_, new)
        await self.__reorder_devices(id_, device['vm'], new['order'])

        return await self.get_instance(id_)

    @private
    async def delete_resource(self, options, device):
        device_dtype = device['attributes']['dtype']
        if options['zvol']:
            if device_dtype != 'DISK':
                raise CallError('The device is not a disk and has no zvol to destroy.')
            if not device['attributes'].get('path', '').startswith('/dev/zvol'):
                raise CallError('Unable to destroy zvol as disk device has misconfigured path')
            zvol_id = zvol_path_to_name(device['attributes']['path'])
            if await self.middleware.call('pool.dataset.query', [['id', '=', zvol_id]]):
                # FIXME: We should use pool.dataset.delete but right now FS attachments will consider
                # the current device as a valid reference. Also should we stopping the vm only when deleting an
                # attachment ?
                await self.middleware.call('zfs.dataset.delete', zvol_id)
        if options['raw_file']:
            if device_dtype != 'RAW':
                raise CallError('Device is not of RAW type.')
            try:
                os.unlink(device['attributes']['path'])
            except OSError:
                raise CallError(f'Failed to destroy {device["attributes"]["path"]}')

    @api_method(VMDeviceDeleteArgs, VMDeviceDeleteResult)
    async def do_delete(self, id_, options):
        """
        Delete a VM device of `id`.
        """
        device = await self.get_instance(id_)
        status = await self.middleware.call('vm.status', device['vm'])
        if status['state'] in ACTIVE_STATES:
            raise CallError('Please stop/resume associated VM before deleting VM device.')

        try:
            await self.delete_resource(options, device)
        except CallError:
            if not options['force']:
                raise

        return await self.middleware.call('datastore.delete', self._config.datastore, id_)

    async def __reorder_devices(self, id_, vm_id, order):
        if order is None:
            return
        filters = [('vm', '=', vm_id), ('id', '!=', id_)]
        if await self.middleware.call('vm.device.query', filters + [('order', '=', order)]):
            used_order = [order]
            for device in await self.middleware.call('vm.device.query', filters, {'order_by': ['order']}):
                if not device['order']:
                    continue

                if device['order'] not in used_order:
                    used_order.append(device['order'])
                    continue

                device['order'] = min(used_order) + 1
                while device['order'] in used_order:
                    device['order'] += 1
                used_order.append(device['order'])
                await self.middleware.call('datastore.update', self._config.datastore, device['id'], device)

    @private
    async def disk_uniqueness_integrity_check(self, device, vm):
        # This ensures that the disk is not already present for `vm`
        def translate_device(dev):
            # A disk should have a path configured at all times, when that is not the case, that means `dtype` is DISK
            # and end user wants to create a new zvol in this case.
            return dev['attributes'].get('path') or zvol_name_to_path(dev['attributes']['zvol_name'])

        disks = [
            d for d in vm['devices']
            if d['attributes']['dtype'] in ('DISK', 'RAW', 'CDROM') and translate_device(d) == translate_device(device)
        ]
        if not disks:
            # We don't have that disk path in vm devices, we are good to go
            return True
        elif len(disks) > 1:
            # VM is mis-configured
            return False
        elif not device.get('id') and disks:
            # A new device is being created, however it already exists in vm. This can also happen when VM instance
            # is being created, in that case it's okay. Key here is that we won't have the id field present
            return not bool(disks[0].get('id'))
        elif device.get('id'):
            # The device is being updated, if the device is same as we have in db, we are okay
            return device['id'] == disks[0].get('id')
        else:
            return False

    @private
    async def validate_path_field(self, verrors, schema, path):
        await check_path_resides_within_volume(verrors, self.middleware, schema, path)

    @private
    async def validate_device(self, device, old=None, update=True):
        vm_instance = await self.middleware.call('vm.get_instance', device['vm'])
        device_obj = DEVICES[device['attributes']['dtype']](device, self.middleware)
        await self.middleware.run_in_thread(device_obj.validate, device, old, vm_instance, update)

        return device

    @private
    async def validate_display_devices(self, verrors, vm_instance):
        devs = await self.get_display_devices(vm_instance)
        if len(devs['spice']) > 1:
            verrors.add('attributes.type', 'Only one SPICE Display device is supported')
        if len(devs['vnc']) > 1:
            verrors.add('attributes.type', 'Only one VNC Display device is supported')

    @private
    async def get_display_devices(self, vm_instance):
        devs = {'spice': [], 'vnc': []}
        for dev in filter(lambda d: d['attributes']['dtype'] == 'DISPLAY', vm_instance['devices']):
            if dev['attributes']['type'] == 'SPICE':
                devs['spice'].append(dev)
            else:
                devs['vnc'].append(dev)
        return devs
=== /usr/lib/python3/dist-packages/middlewared/plugins/vm/__pycache__/vm_devices.cpython-311.pyc
�
A7�j[���ddlZddlZddlZddlZddlZddlZddlZddlZ	ddl
m
 Z
  ddl
mZmZmZmZmZmZmZmZmZmZmZmZm␦Z␦mZmZmZmZddl m!Z!ddl"m#Z#ddl$m%Z%m&Z&ddl'm(Z(m)Z)m*Z*m+Z+dl,m-Z-dd	l.m/Z/m0Z0d
d
 l1m2Z2d
d
 l3m4Z4d
l5m6Z6dZ7ej8d��Z9Gd�de	j:��Z;Gd�de)��Z<dS)�N)�
VMDeviceEntry�VMDeviceIotypeChoicesArgs�MDeviceIotypeChoicesResult�VMDeviceNicAttachChoicesArgs�VMDeviceNicAttachChoicesResult�VMDeviceUpdateArgs�VMDeviceUpdateResult�VMDeviceVirtualSizeArgs�VMDeviceVirtualSizeResult)� check_path_resides_within_volume)�has_internal_path)�zvol_name_to_path�zvol_path_to_name)�	CallError�
ACTIVE_STATES)�qcow2�qed�raw�vdi�vhdx�vmdkz([0-9]+/){2}[0-9]+c�ror���IOTYPE_CHOICES)�DEVICES)�
                                                               �eZdZdZejej��d���Zejed�����Z	ejej
d��d���Z
        ejej��d���Z
VMDeviceModel�  vm_deviceT)�
__name__�                   primary_key)�	encryptedvm_vm.id)�index)nullableN)
__module__�
__tablename__�sa�Column�Integer�id�JSON�
attributes�
ForeignKey�vm_id�order���C/usr/lib/python3/dist-packages/middlewared/plugins/vm/vm_devices.pyr.r./s��������M�	���:�2�:�<�<�T�	2�	2�	2�B�␦���7�2�7�T����3�3�J�
                                                                                                                                                                         �B�I�m�b�m�J�/�/�t�
                                                                                                                                                                                            <�
                                                                                                                                                                                              <�
                                                                                                                                                                                                <�E�
                                                                                                                                                                                                    �B�I�j�b�j�l�l�T�
                                                                                                                                                                                                                     2�
                                                                                                                                                                                                                       2�
                                                                                                                                                                                                                         2�E�E�ErBr.c��eZdZGd�d��Zed���Zedededefd���ed%d	���Z	ed
���Z
e
 e
d e
 g�
���Zed
     eedg�
          ��edd���d�����Ze
                          eed
                             g�
                               ��d���Ze
                                       eed
                                          g�
                                            ��d���Zed���Ze
                                                          e␦e
                                                             g�
                                                               ��d���Ze
                                                                       eed
                                                                          g�
                                                                            ��d���Zed&d���Z e
                                                                                             e!e"��d␦���Z#e
                                                                                                           e$e%��d��Z&ed���Z'e
                                                                                                                              e(e)��d���Z*d�Z+ed���Z,ed ���Z-ed'd"���Z.ed#���Z/ed$���Z0dS)(�VMDeviceServicec�&�eZdZdZdZdZdZdZZ	dS)�VMDeviceService.Configz	vm.devicezvm.device.extend_devicezservice.vm.device�	VM_DEVICEN)
cli_namespace�ace�	datastore�datastore_extend�
�!�           role_prefixr�entryrArBrC�ConfigrG:s-�������	��	��+�
   ����rBrO�Z�|j�d|��tjd��}	t	j|jjd���5}g}	|j��}|s|�	���n�|r�|�
��|�
    ��}	|	r�	tt	�d������}
|j|
|��nY#t $r1|j�d|	�d����YnwxYw|j�d����|j���}
                                                  |
                                                   r'|�|
                                                        �
����|���}
         |
          kr,|rd	�|��nd
t1d
��||
   ���	ddd��dS#1swxYwYdS#t2j␦f$r}t1d
NzRunning command: %rz               |�����d}~wwxYw)
(\d+\.\d+)T)�stdout�stderr�textr"z␦Invalid progress value: %rzqemu-img output: %rr�
z␦No error details availablezqemu-img convert failed: z$Failed to execute qemu-img convert: )logger�info�re�compile�
subprocess�Popen�PIPErQreadline�poll�strip�search�round�float�group�
                                                                    set_progress�
progress_desc�progress_pattern�process�wait�joinrOSError�SubprocessError)�selfcmd_argsr�
                                       stderr_data�output�line�progress_match�progress_value�remaining_stderr�
                                                                                                              return_code�
stderr_msg�es               rC�run_convert_cmdzVMDeviceService.run_convert_cmdBs���
                                                                                  �
[�                                                                                 �.999�:�m���"	H�!��!��!���	���
� �
   �K�$�^�4�4�6�6�F��g�l�l�n�n�&@���
K�%�|�|�~�~��)9�)@�)@��)F�)F��K�k�16�u�^�=Q�=Q�RS�=T�=T�7U�7U�1V�1V�� 0�� 0��� O� O� O� O��#-�k�k�k� $�
                                                                                                       � 3� 3�4P�R`�Rf�Rf�gh�Ri�Ri� j� j� j� j� j�k����!�K�-�-�.C�T�J�J�J�K�"$+�>�#6�#6�#8�#8� �#�A��&�&�'7�'=�'=�'?�'?�@�@�@�%�l�l�n�n�
                                                                                                                                                                                                                                        ��!�#�#�;F�!h����;�!7�!7�!7�Lh�J�␦#�$L�
[��@�␦�3�4��␦Z�ZH��;    H�	H�F�1�F�F�G�G�
                                              G�����	H���sb�,G=�A!G0�?AD�?G0�8D;�8G0�:D;�;B'G0�#
jddd|gddd���}tj |j                                                                                 G=�0G4�4G=�7G4�8G=�=H*�H%�%H*�schema�	file_path�return���tj�|��st||�d�j���	t
��dS#t
      j
       $r}t||�����d}~wt$rt|d	|�d
|j
$r}t|dj
      |�����d}~wwxYw)
--output=jsonT)�capture_outputrS�checkzolute path.qemu-imgrVz
                                       virtual-sizez1Failed to run command to determine virtual size: z$Unable to determine virtual size of �: zFailed to decode json output: )�os�path�isabsr!�errno�EINVALrYr�json�loadsrQ�CalledProcessErrorKeyError�JSONDecodeError)rmr|r}�rvrzs     rC�virtual_size_implz!VMDeviceService.virtual_size_impljs2���w�}�}�Y�'�'�	d�!�&�Y�*T�*T�*T�V[�Vb�c�c�
        P��V�_�i�@�#��␦�        ���B�                              c�
                                     �:�b�i�(�(��8�
                                                   8���,�	c�	c�	c�!�&�*a�^_�*a�*a�b�b�
                                                                                                      b������	m�	m�	m�!�&�*k�QZ�*k�*k�`b�`i�*k�*k�l�l�
                                                                                                                                                                  l��#�	P�	P�	P�!�&�*N�1�*N�*N�O�O�
                                                                                                                                                                                                             O�����	P���s#�:A:�:C*�	B�6C*�C%�%C*Fc�*�|�d��r#tj�|��dkrt	||�d�t
j���d}	|jd|��}|r�|ddkrt	||�d�t
j���|j|��}t|d	��r't	||�d
|d	�d
          �t
j
���nt	||�d
            �t
j
 ���nP#t$rC}|jt
�t!|rt	||�d
���n|d�Yd}~d}~wwxYw|�s(tj�|��}	|jdtj�|����ddkrt	||�d�t
j���|jd��}t|d	��r't	||�d
|d	�d
          �t
j
���nH#t$r;}|jt
�tt	||�d
���|d�d}~wwxYw|S)Nz/mnt/z/mntz is an invalid locationzfilesystem.stat�type�FILEz is not a filezfilesystem.statfs�sourcez  is in a protected system path (�)z( already exists and would be overwritten� does not exist�	DIRECTORYz is not a directoryrealpath)�
startswithr�r��dirnamer!r�r��
middleware�	call_syncr�EACCES�EEXISTrENOENT)	rm�dipr|�converting_from_image_to_zvol�st�vfsrz�sp�dsts	         rC�alidate_convert_disk_imagez+VMDeviceService.validate_convert_disk_image~s����~�~�g�&�&�	[�"�'�/�/�#�*>�*>�&�*H�*H�!�&�S�*K�*K�*K�U�\�Z�Z�
��f�:��'�'�␦)�&�S�2J�2J�2J�E�L�␦Y�␦Y�Y�␦�o�/�/�0C�S�I�I��$�S��]�3�3��␦)��R�R�#�h�-�R�R�R��                                                                                                                                                                               Z�
&�␦�o�/�/�0A�2�7�?�?�SU�CV�CV�W�W���v�;�+�-�-�␦)�&�R�2N�2N�2N�PU�P\�␦]�␦]�]�␦�o�/�/�0C�S�␦�_�U�U��$�S��]�3�3��␦)��Q�Q��X��Q�Q�Q���	"��w�%�,�&�&�0�[�␦)�&�S�2K�2K�2K�U�\�␦Z�␦Z�Z�[��T�!�[�[�[�[�[�����	"����-�	&������%�%�B�
                                                                                                                                 ����
&����e�l�*�*�␦)�&�R�2J�2J�2J�E�L�␦Y�␦Y�Y�␦�%�����                                                                                    �
�	s2�␦B=D�
E%�"9E � E%�
            B?I
               �

J�6J
    �
     J���|�d���dd��}tj�d|�dd����}|j�d|gdgd���}|st||��tj	���|d	d
d
 krt||�d
        �tj
�tjt|��rt||�d
|��st||��tj	���|j�dgd�g��D]�}|d�d��}|rr||krl	|j�d|d��dddkr't||�dd�d�tj�����#t $rY��wxYw��|d	|fS)␦Nz
/dev/zvol/�+� �	/dev/zvolzzfs.resource.query_impl�volsize)�paths�
propertiesr�rr��VOLUMEz is not a volumez is in a protected system path�vm.device.query)zattributes.dtype�=�DISKr=r��vm.get_instance�vm�status�state�RUNNINGz is part of running VM. �namez must be stopped first)�
                                                                                                                                                                                                                  removeprefix�replacer�r�rjr�r�r!r�r�r�rr��exists�get�EBUSYr )	rm�zvpr|�ptn�ntp�zv�i�vmzvr�s	         rC�validate_convert_zvolz%VMDeviceService.validate_convert_zvol�s�����|�,�,�4�4�S�#�>�>���g�l�l�;��
                                                                                              �
&��                                                                                            �C��(=�(=�>�>��
  %�␦�e�I�;�
            7�
              7�
�
��	S�!�&�S�*C�*C�*C�U�\�R�R�
&�!�&�S�*D�*D�*D�e�l�S�S�        R�
#��     S�!�&�S�*R�*R�*R�TY�T`�a�a�
                                   a������$�$�	S�!�&�S�*C�*C�*C�U�\�R�R�
                                                                         R���*�*�+<�?`�?`�?`�>a�b�b�
                                                                                                    	�
                                                                                                         	�A��\�?�&�&�v�.�.�D��
���
   �
    �	���2�2�3D�a��g�N�N�B��(�|�G�,�	�9�9�-�"�#�c�c�r�&�z�c�c�c�!�K�␦�␦�␦�:��
                                                                                (�����D�������!�u�c�zs�<A␦G�
G$�#G$�VM_DEVICE_READ)�rolesc�:�|�d|d��S)a
        Get the virtual size of a disk image using qemu-img info.

        Args:
            file_path: Absolute path to the disk image file

        Returns:
            Virtual size in bytes (int)

        Raise:
            ValidationError if any failure occurs
        zvm.device.virtual_sizer�)r�)rm�datas  rC�
                                                  virtual_sizezVMDeviceService.virtual_size�s��$�%�%�&>��V�
}|d}|dd}}       n|d     z                                                                                  �M�MMrB�VM_DEVICE_WRITE�vm.device.convertr")�lock�lock_queue_sizec	�0�d}|d�t��}|d�t��}|r|s|s|s|dtj���d}|r␦|dz
}	|�|||��}
|�|��\}
       }
        gd
|r�|�||   �}
d
 ��}||
ddkr�tdtj
|dz
   ����}tdtj
|
dddz
    ����}t||
            d�d|�d|�d�tj
�                       ���|
 dd||
��}tD]7}|�d|����r|
 ddd||
||    |g��|sI|t|d␦dt����tj���|�|
rG|j�d|d|
d|
dd���}|�d� ��dS)!z�
        Convert between disk images and ZFS volumes. Supported disk image formats         are qcow2, qed, raw, vdi, vhdx, and vmdk. The conversion direction is determined         automatically based on file extension.
        r�r��
             destinationz@One path must be a disk image and the other must be a ZFS volumeFz.sourceTzConvert to zvol progressz
 too small (~zG). Minimum size must be �Gz-Or)�.z-fz0Destination must have a valid format extension: z, zfilesystem.chown�uid�gid)r�r�r�)�zConvert to disk image progress)r��convertz-pr�r�r��valuer"i@r�z
dest_is_imager��                                                                                                                          raise_error)endswith�VALID_DISK_FORMATSr!r�r�r�r�r��max�math�ceil�ENOSPC�extend�lowerrjr{r�r��	wait_sync)rmrr�r|�source_is_image�
                source_image�zvolror�r��
�                                       abs_zvolpathrnr��vshgb�zvhgb�dl�fmt�	chown_jobs                    rCr�zVMDeviceService.convert���%��␦�x�.�␦1�␦1�2D�␦E�␦E���]�+�4�4�5G�H�H�
�	��	�}�	�"��R��
�                              ���
 ).%�
     ␦�
	=�
          �i�
�&�D�,0�     �F�>�L��
        )�6�M�M�
                �n�
b����d�F����L�0�0�0��F�
                    (�	���&�"�Z�.�	�	�L�b��.�y�9�'�B�B�B�A�t�y���)C�D�D�E�E��A�t�y��L�)9�)�)D�W�)M�QZ�)[�\�\�]�]��%�␦��&�z�X�X��X�X�PU�X�X�X��L����
�O�O�T�5�,�
           �E�
              F�
                F�
                  F�
���;�;�y�3�y�y�)�)�␦��O�O�T�5�$��\�<�$X�Y�Y�Y��E�␦&�␦�f�t�y�y�Qc�Gd�Gd�f�f��L����
�X�s�M:::�,�    2��     2���1�1�"��m�,�R��Y�r�%�y�Q�Q���I�                       	
 �
  �D�
     �
      1�
        1�
          1��trBc��K�i}|j�ddgd�gd�gggd�giddg���{V��}|D]}|d	||d
<�|S)
     z>
        Returns disk choices for device type "DISK".
        zzfs.dataset.unlocked_zvols_fast�OR)�
attachmentr�N)zattachment.methodr�zvm.devices.query)�ror�F�
ATTACHMENT�RONr�r��r��call)rm�out�zvolsr�s    rC�
                                                 disk_choiceszVMDeviceService.disk_choices8s�����
��␦�o�*�*�
��t�$�    -��1�1�1�3a�3a�3a�b�c�"�"�"�0�

�
�
�
�
�
�
�
��␦�	-�	-�D� $�V�
                         �C��V�
                               �
                                �
                                 ��
rBc��(K�d�tD��S)z6
        IO-type choices for storage devices.
        c��i|]}||��SrArA)�.0�ks  rC�
<dictcomp>z2VMDeviceService.iotype_choices.<locals>.<dictcomp>Ps␦��-�-�-���1�-�-�-rBr#�rms rC�iotype_choiceszVMDeviceService.iotype_choicesKs����
.�-�n�-�-�--rBc��K�|dr|dd|d<|ds3|dddkrd|d<nddvrd	|d<nd
|d<|S)
extend_devicezVMDeviceService.extend_deviceRs~����ces  rC�
                                                  �$�<�	.�$�<��F�4�L��g��	'��l�#�G�,��7�7�"&��w����
rBc�@�|j�ddgd�i��S)z=                                                                                    �%�g�.�/�A�A�"&��w���"&��w���
        Available choices for NIC Attach attribute.
        zinterface.choices�exclude)�epair�tap�vnet)r�r�r�s rC�nic_attach_choicesz"VMDeviceService.nic_attach_choices_s)��
��(�(�)<�y�Jb�Jb�Jb�>c�d�ddrB��dK�d�|j�ddddd����d{V��D��S)z7
        Available choices for Bind attribute.
        c�,�i|]}|d|d��S)�addressrA)r��ds  rCr�z0VMDeviceService.bind_choices.<locals>.<dictcomp>ks/��
�
�
�+,�A�i�L�!�I�,�
�
�
rBzinterface.ip_in_useT)�static�anyloopbackNr�r�s rC�
                                                     bind_choiceszVMDeviceService.bind_choicesfsg����

�
�6:�o�6J�6J�%�$�t�QU�'V�'V�7�7�1�1�1�1�1�1�
�
�
�	
rBN��PK�|dd}|dkr�|d�dd��}|r�|d�d��d|d���d	�}|j�d
|d
  �d
����|j�d|d
dd␦t|dd��|gd���d{V��r␦td|�dj<|j�d|���d{V��n�|dkr�|d�dd��r |r�|dd|ddkrc|dd}t
�����|S)Nr=r�r��
                create_zvolF�	zvol_namer��
                                            zvol_volsize)r�r�r�zCreating ZVOL r�z with volsize r�z'pool.dataset.recommended_zvol_blocksize�/r"r�
                                                                                                                                                volblocksizezpool.dataset.creater�r�T�sizer�truncatez-s)r�z$Failed to create or update raw file r�)
                                                                                                                                                                                                                                                   �poprUrfr�r��splitr�str�
returncoderR)	rmr��old�
                         device_dtyper�
update_devicezVMDeviceService.update_deviceqs����L�)�'�2�
                                                         �
                                                          �6�
                                                             !�
N� ��.�2�2�;�?�?�$�#�L�1�5�5�n�E�E���                          !�␦�|�␦,�␦0�␦0���␦F�␦F�K�␦�
�
 �
  �!�!�"l�:�f�3E�"l�"l�U_�`i�Uj�"l�"l�m�m�m�'+��';�';�=�z�&�?Q�?W�?W�X[�]^�?_�?_�`a�?b�(�(�"�"�"�"�"�"��.<�
"��\�"�&�&�x��6�6�#��#�L�)�&�1�T�,�5G��5O�O�O��
\�� Z�t� Z� Z�r�y� Z� Z�[�[�[��                �%�f�-�D�␦�J��c�$�|�2D�V�2L�.M�.M�t��\a�b�b�b�b�b�b�b�b�b�B��}�
                               rBc��VK�|�|d����d{V��}|�|���d{V��}|j�d|jj|���d{V��}|�||d|d���d{V��|�|���d{V��S)a
        Create a new device for the VM of id `vm`.

        If `attributes.dtype` is the `RAW` type and a new raw file is to be created, `attributes.exists` will be
        passed as false. This means the API handles creating the raw file and raises the appropriate exception if
        file creation fails.

        If `attributes.dtype` is of `DISK` type and a new Zvol is to be created, `attributes.create_zvol` will be
        passed as true with valid `attributes.zvol_name` and `attributes.zvol_volsize` values.
        F)�updateNzdatastore.insertr�r@�validate_devicerr�r��_configrJ�!_VMDeviceService__reorder_devices�
                                                                                                          get_instance)rmr��id_s   rC�	do_createzVMDeviceService.do_create�s�����␦�)�)�$�u�)�=�=�=�=�=�=�=�=���'�'��-�-�-�-�-�-�-�-���O�(�(�
                                                                                                                                                                                                                                             ��
                                                                                                                                                                                                                                               � 6��
�
�
�
�
�
�
�
���$�$�S�$�t�*�d�7�m�D�DDDDDDDD��&�&�s�+�+�+�+�+�+�+�++rBc��BK�|�|���d{V��}tj|��}|�di��}|�|��|d�|��|�||���d{V��}|�||���d{V��}|jd|j	j
||���d{V��|�
            ||d|d���d{V��|�|���d{V��S)z�
        Update a VM device of `id`.

        Pass `attributes.size` to resize a `dtype` `RAW` device. The raw file will be resized.
        Nr=�datastore.updater�r@)
                                 r%�copydeepcopyrr!r"rr�r�r#rJr$)rmr&r�r��new�	new_attrss      rC�	do_updatezVMDeviceService.do_update�sU�����(�(��-�-�-�-�-�-�-�-���m�F�#�#���H�H�\�2�.�.�	�
                                                                                                                                                                                                        �
�
�4�
  �L  �+++��(�(��f�5�5�5�5�5�5�5�5���&�&�s�F�3�3�3�3�3�3�3�3���o�"�"�#5�t�|�7M�s�TW�X�XXXXXXXX��$�$�S�&��,��G�
                                                                                                              �E�EEEEEEEE��&�&�s�+�+�+�+�+�+�+�++rBc��vK�|dd}|dr�|dkrtd���|d�dd�����std	���t|dd��}|j�d
d
 d
j|dd��dS#t$rtd|dd�����wxYwdS)Nr=r�r�r�z4The device is not a disk and has no zvol to destroy.r��r�z<Unable to destroy zvol as disk device has misconfigured pathzpool.dataset.queryr;r�zzfs.dataset.deleteraw_filer�z␦Device is not of RAW type.zFailed to destroy )	r�r�r␦r�r�r��unlinkrk)rm�optionsr�rzvol_ids     rC�delete_resourcezVMDeviceService.delete_resource�s������l�+�G�4�
                                                            �
                                                             �6�?�
Jo�*�*�+?��I�I�I�I�I�I�I�I�I�G��_�)�)�*>�$��W�AU�@V�W�W�W�W�W�W�W�W�
                             �:�
U�����V�L�5I�&�5Q� S� S�T�T�T��␦�	U�u�$�$�� <�=�=�=�
     	U�	Us
)D6c��K�|�|���d{V��}|j�d|d���d{V��}|dtvrt	d���	|�||���d{V��n#$r
                                                                        |ds�YnwxYw|j�d|jj|���d{V��Sz-
        Delete a VM device of `id`.
        Nz	vm.statusr�r�z;Please stop/resume associated VM before deleting VM device.�forcezdatastore.deleter%r�r�r&r5r#rJ)rmr&r3r�r�s     rC�	do_deletezVMDeviceService.do_delete�s����
�(�(��-�-�-�-�-�-�-�-���+�+�K����F�F�F�F�F�F�F�F��
                                                  �'�?�m�
                                                         +�
                                                           +�Y�Z�Z�
                                                                   Z�	��&�&�w��7�7�
                                                                                     7�
                                                                                       7�
                                                                                         7�
                                                                                           7�
                                                                                             7�
                                                                                               7�
                                                                                                 7�
��      ���␦�_�)�)�*<�d�l�>T�VY�Z�Z�Z�Z�Z�Z�Z�ZZs�$B�B�Bc��<K�|�dSdd|fdd|fg}|j�d|dd|fgz���d{V��r�|g}|j�d|ddgi���d{V��D]�}|ds�#�
cc<|d|v�␦|�|d��|j�d     |jj|d|���d{V����dSdS)                                                                                |d|vr|�|d���1t|��z|d<|d|vr␦|dxxz
Nr�r�r;z!=r�r@order_byr"r))r�r�rh�minr#rJ)rmr&r?r@�filters�
used_orderr�s       rC�__reorder_devicesz!VMDeviceService.__reorder_devices�s�����
                                                                                  �=�
                                                                                     �F��#�u�%��d�C�'8�9����%�%�&7��W�c�SX�DY�CZ�9Z�[�[�
                                                                                                                                        [�
                                                                                                                                          [�
                                                                                                                                            [�
                                                                                                                                              [�
                                                                                                                                                [�
                                                                                                                                                  [�	m�␦��J� $�� 4� 4�5F��R\�_f�^g�Qh� i� i�␦i�␦i�␦i�␦i�␦i�␦i�
m�
m���g�����'�?�*�4�4��%�%�f�W�o�6�6�6��"%�j�/�/�A�"5��w���W�o�␦�3�3�␦�7�O�O�O�q�(�O�O�O��W�o�␦�3�3�␦�!�!�&��/�2�2�2�␦�o�*�*�+=�t�|�?U�W]�^b�Wc�ek�l�l�l�l�l�l�l�l�l�l�	m�	m�
m�
mrBc��d��K�d����fd|dD��}|sdSt|��dkrdS��d��s+|r)t|�d����
                                                       S��d��r%�d|�d��kSdS)	Nc�n�|d�d��p␦t|dd��S)Nr=r�r)r�r)�devs rC�translate_devicezIVMDeviceService.disk_uniqueness_integrity_check.<locals>.translate_device�s6���|�$�(�(��0�0�e�4E�c�,�FW�Xc�Fd�4e�4e�
                                                                                                                                                                                                                                                               erBc�d��g|],}|dddv��|������k�*|��-S)r=r�)r�r�r�rA)r�r	r�rBs  ��rC�
<listcomp>zCVMDeviceService.disk_uniqueness_integrity_check.<locals>.<listcomp>s\���
�
�
�Hw�Hw�HwrB�devicesTr"Fr;r)�lenr��bool)rmr�r��disksrBs `  @rC�disk_uniqueness_integrity_checkz/VMDeviceService.disk_uniqueness_integrity_check�s�������	f�	f�	f�

�
�
�
�
��)�}�
�
�
��Z�Z�!�^�^��5��␦�␦�D�!�!�      �e�     ��E�!�H�L�L��.�.�/�/�/�
�Z�Z��  ��$�<�5��8�<�<��#5�#5�5�                               /�
run_in_threadvalidate)rmr�r␦r!� 5��5rBc��DK�t||j||���d{V��dS�N)rr�)rm�verrorsr|r�s    rC�validate_path_fieldz#VMDeviceService.validate_path_fields5����.�w����QU�V�VVVVVVVVVVrBTc���K�|j�d|d���d{V��}t|dd||j��}|j�|j||||���d{V��|S)Nr�r�r=r�)r�r�r%�
                               vm_instance�
device_objs      rCr"zVMDeviceService.validate_devices����� �O�0�0�1B�F�4�L�Q�Q�Q�Q�Q�Q�Q�Q�
                                                                                            ��V�L�1�'�:�;�F�D�O�T�T�
rBc��K�|�|���d{V��}t|d��dkr|�dd��t|d��dkr|�dd��dSdS)N�spicer"zattributes.typez*Only one SPICE Display device is supported�vncz(Only one VNC Display device is supported)�get_display_devicesrF�add)rmrLrQ�devss    rC�validate_display_devicesz(VMDeviceService.validate_display_devices!s������-�-�k�:�:�:�:�:�:�:�:��
                                                                                                                                                                                                                                                                                                                       �t�G�}�
                                                                                                                                                                                                                                                                                                                             �
                                                                                                                                                                                                                                                                                                                             ��
 !�
   !�
     �K�K�)�+W�
               X�
                 X�
                   X�
                     �t�E�{�

                            a�
                              �
                               �
                                �K�K�)�+U�
                                          V�
                                            V�
                                              V�
                                                V�
                                                  V�
                                                     �
                                                      rBc���K�ggd�}td�|d��D]K}|dddkr|d�|���0|�|���L|S)	N)rTrUc�&�|dddkS)Nr=r��DISPLAYrA)r	s rC<lambda>z5VMDeviceService.get_display_devices.<locals>.<lambda>,s��A�l�O�G�$<�	�$I�rBrEr=r��SPICErTrU)�filterrh)rmrQrXrAs    rCrVz#VMDeviceService.get_display_device�$�$�S�)�)�)�)��U��␦I�;�W`�Ka�b�b�	(�	(�C��<� ��(�G�3�3��W�
                  �"�"�3�'�'�'�'��
                                  rB)FrK)NT)1r4r5r6rOrr{r�intr�r�r�rrrr�rrrr�r
rrrrr�r�r'rrr.r5r                                                             r
r
�W�␦�@�Z!�� ����ArBrCrErE8s���������������
N�
  ��
N��� �!����
	�S�!�1�5�5�5�E�E�6�5�
                             ��
                               E�N�Z�'�)B�K[�J\�]�]�]���^�]��$�Z�)�+F�O_�N`�a�a�a�.�.�b�a�.�
�
�
�W�
��Z�,�.L�Ue�Tf�g�g�g�e�e�h�g�e�
                               �Z�'�)B�K[�J\�]�]�]�
�
�^�]�
�W���rBrE)=r*r�r�r�r�rWrY�middlewared.sqlalchemy��(
sqlalchemyr8�middlewared.apir�middlewared.api.currentrrrrr	r
r
 r
rrrrrrrrr�middlewared.async_validatorsr�middlewared.plugins.zfs.utilsr�middlewared.plugins.zfs_.utilsrr␦�middlewared.servicerrr�middlewared.utilsr�middlewared.service_exceptionr r!�devices.storage_devicesr$rEr%�utilsr&r�rX�RE_PPTDEV_NAME�Modelr.rErArBrC<module>ros���
                                                                                                                                                                                                                                                                           �
                                                                                                                                                                                                                                                                            �
                                                                                                                                                                                                                                                                             �
                                                                                                                                                                                                                                                                              �
                                                                                                                                                                                                                                                                               �
                                                                                                                                                                                                                                                                                �
                                                                                                                                                                                                                                                                                 �
                                                                                                                                                                                                                                                                                  �
                                                                                                                                                                                                                                                                                   �
                                                                                                                                                                                                                                                                                    �
                                                                                                                                                                                                                                                                                     �
                                                                                                                                                                                                                                                                                      �
                                                                                                                                                                                                                                                                                       �
                                                                                                                                                                                                                                                                                        �
                                                                                                                                                                                                                                                                                         �
                                                                                                                                                                                                                                                                                          �	�	�	�	�	��	�	�����#�#�#�#�#�#�&�&�&�&�&�&�������������������������������������������*J�I�I�I�I�I�;�;�;�;�;�;�O�O�O�O�O�O�O�O�D�D�D�D�D�D�D�D�D�D�D�D�!�!�!�!�!�!�K�K�K�K�K�K�K�K�3�3�3�3�3�3������� � � � � � �C���␦�1�2�2��3�3�3�3�3�B�H�3�3�3�y�y�y�y�y�k�y�y�y�y�yrB### API model
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py:24:    'VMDeviceConvertArgs', 'VMDeviceConvertResult',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-25-    'VMDeviceVirtualSizeArgs', 'VMDeviceVirtualSizeResult'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-26-]
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-27-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-28-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-29-class VMCDROMDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-30-    dtype: Literal['CDROM']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-31-    """Device type identifier for CD-ROM/DVD devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-32-    path: NonEmptyString = Field(pattern=r'^[^{}]*$')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-33-    """Path must not contain "{", "}" characters, and it should start with "/mnt/"."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-34-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-35-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-36-class VMDisplayDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-37-    dtype: Literal['DISPLAY']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-38-    """Device type identifier for display/graphics devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-39-    resolution: Literal[
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-40-        '1920x1200', '1920x1080', '1600x1200', '1600x900',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-41-        '1400x1050', '1280x1024', '1280x720',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-42-        '1024x768', '800x600', '640x480',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-43-    ] = '1024x768'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-44-    """Screen resolution for the virtual display."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-45-    port: int | None = Field(default=None, ge=5900, le=65535)
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-46-    """VNC/SPICE port number for remote display access. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-47-    web_port: int | None = None
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-48-    """Web-based display access port number. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-49-    bind: NonEmptyString = '127.0.0.1'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py:438:class VMDeviceConvertArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-439-    source: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-440-    """Source path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-441-    destination: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-442-    """Destination path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-443-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-444-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py:445:class VMDeviceConvertResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-446-    result: bool
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-447-    """Whether the conversion operation was successful."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-448-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-449-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-450-@single_argument_args('vm_virtual_size')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-451-class VMDeviceVirtualSizeArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-452-    path: str
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-453-    """Absolute path to the disk image."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-454-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-455-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-456-class VMDeviceVirtualSizeResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-457-    result: int
/usr/lib/python3/dist-packages/middlewared/api/v25_10_2/vm_device.py-458-    """The virtual size of the disk image in bytes."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py:24:    'VMDeviceConvertArgs', 'VMDeviceConvertResult',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-25-    'VMDeviceVirtualSizeArgs', 'VMDeviceVirtualSizeResult'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-26-]
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-27-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-28-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-29-class VMCDROMDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-30-    dtype: Literal['CDROM']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-31-    """Device type identifier for CD-ROM/DVD devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-32-    path: NonEmptyString = Field(pattern=r'^[^{}]*$')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-33-    """Path must not contain "{", "}" characters, and it should start with "/mnt/"."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-34-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-35-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-36-class VMDisplayDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-37-    dtype: Literal['DISPLAY']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-38-    """Device type identifier for display/graphics devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-39-    resolution: Literal[
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-40-        '1920x1200', '1920x1080', '1600x1200', '1600x900',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-41-        '1400x1050', '1280x1024', '1280x720',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-42-        '1024x768', '800x600', '640x480',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-43-    ] = '1024x768'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-44-    """Screen resolution for the virtual display."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-45-    port: int | None = Field(default=None, ge=5900, le=65535)
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-46-    """VNC/SPICE port number for remote display access. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-47-    web_port: int | None = None
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-48-    """Web-based display access port number. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-49-    bind: NonEmptyString = '127.0.0.1'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py:438:class VMDeviceConvertArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-439-    source: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-440-    """Source path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-441-    destination: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-442-    """Destination path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-443-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-444-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py:445:class VMDeviceConvertResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-446-    result: bool
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-447-    """Whether the conversion operation was successful."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-448-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-449-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-450-@single_argument_args('vm_virtual_size')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-451-class VMDeviceVirtualSizeArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-452-    path: str
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-453-    """Absolute path to the disk image."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-454-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-455-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-456-class VMDeviceVirtualSizeResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-457-    result: int
/usr/lib/python3/dist-packages/middlewared/api/v25_10_5/vm_device.py-458-    """The virtual size of the disk image in bytes."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py:24:    'VMDeviceConvertArgs', 'VMDeviceConvertResult',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-25-    'VMDeviceVirtualSizeArgs', 'VMDeviceVirtualSizeResult'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-26-]
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-27-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-28-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-29-class VMCDROMDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-30-    dtype: Literal['CDROM']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-31-    """Device type identifier for CD-ROM/DVD devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-32-    path: NonEmptyString = Field(pattern=r'^[^{}]*$')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-33-    """Path must not contain "{", "}" characters, and it should start with "/mnt/"."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-34-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-35-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-36-class VMDisplayDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-37-    dtype: Literal['DISPLAY']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-38-    """Device type identifier for display/graphics devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-39-    resolution: Literal[
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-40-        '1920x1200', '1920x1080', '1600x1200', '1600x900',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-41-        '1400x1050', '1280x1024', '1280x720',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-42-        '1024x768', '800x600', '640x480',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-43-    ] = '1024x768'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-44-    """Screen resolution for the virtual display."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-45-    port: int | None = Field(default=None, ge=5900, le=65535)
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-46-    """VNC/SPICE port number for remote display access. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-47-    web_port: int | None = None
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-48-    """Web-based display access port number. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-49-    bind: NonEmptyString = '127.0.0.1'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py:438:class VMDeviceConvertArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-439-    source: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-440-    """Source path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-441-    destination: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-442-    """Destination path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-443-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-444-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py:445:class VMDeviceConvertResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-446-    result: bool
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-447-    """Whether the conversion operation was successful."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-448-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-449-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-450-@single_argument_args('vm_virtual_size')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-451-class VMDeviceVirtualSizeArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-452-    path: str
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-453-    """Absolute path to the disk image."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-454-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-455-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-456-class VMDeviceVirtualSizeResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-457-    result: int
/usr/lib/python3/dist-packages/middlewared/api/v25_10_1/vm_device.py-458-    """The virtual size of the disk image in bytes."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py:24:    'VMDeviceConvertArgs', 'VMDeviceConvertResult',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-25-    'VMDeviceVirtualSizeArgs', 'VMDeviceVirtualSizeResult'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-26-]
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-27-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-28-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-29-class VMCDROMDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-30-    dtype: Literal['CDROM']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-31-    """Device type identifier for CD-ROM/DVD devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-32-    path: NonEmptyString = Field(pattern=r'^[^{}]*$')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-33-    """Path must not contain "{", "}" characters, and it should start with "/mnt/"."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-34-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-35-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-36-class VMDisplayDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-37-    dtype: Literal['DISPLAY']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-38-    """Device type identifier for display/graphics devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-39-    resolution: Literal[
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-40-        '1920x1200', '1920x1080', '1600x1200', '1600x900',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-41-        '1400x1050', '1280x1024', '1280x720',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-42-        '1024x768', '800x600', '640x480',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-43-    ] = '1024x768'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-44-    """Screen resolution for the virtual display."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-45-    port: int | None = Field(default=None, ge=5900, le=65535)
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-46-    """VNC/SPICE port number for remote display access. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-47-    web_port: int | None = None
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-48-    """Web-based display access port number. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-49-    bind: NonEmptyString = '127.0.0.1'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py:438:class VMDeviceConvertArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-439-    source: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-440-    """Source path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-441-    destination: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-442-    """Destination path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-443-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-444-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py:445:class VMDeviceConvertResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-446-    result: bool
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-447-    """Whether the conversion operation was successful."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-448-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-449-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-450-@single_argument_args('vm_virtual_size')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-451-class VMDeviceVirtualSizeArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-452-    path: str
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-453-    """Absolute path to the disk image."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-454-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-455-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-456-class VMDeviceVirtualSizeResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-457-    result: int
/usr/lib/python3/dist-packages/middlewared/api/v25_10_4/vm_device.py-458-    """The virtual size of the disk image in bytes."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py:24:    'VMDeviceConvertArgs', 'VMDeviceConvertResult',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-25-    'VMDeviceVirtualSizeArgs', 'VMDeviceVirtualSizeResult'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-26-]
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-27-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-28-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-29-class VMCDROMDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-30-    dtype: Literal['CDROM']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-31-    """Device type identifier for CD-ROM/DVD devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-32-    path: NonEmptyString = Field(pattern=r'^[^{}]*$')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-33-    """Path must not contain "{", "}" characters, and it should start with "/mnt/"."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-34-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-35-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-36-class VMDisplayDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-37-    dtype: Literal['DISPLAY']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-38-    """Device type identifier for display/graphics devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-39-    resolution: Literal[
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-40-        '1920x1200', '1920x1080', '1600x1200', '1600x900',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-41-        '1400x1050', '1280x1024', '1280x720',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-42-        '1024x768', '800x600', '640x480',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-43-    ] = '1024x768'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-44-    """Screen resolution for the virtual display."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-45-    port: int | None = Field(default=None, ge=5900, le=65535)
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-46-    """VNC/SPICE port number for remote display access. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-47-    web_port: int | None = None
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-48-    """Web-based display access port number. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-49-    bind: NonEmptyString = '127.0.0.1'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py:438:class VMDeviceConvertArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-439-    source: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-440-    """Source path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-441-    destination: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-442-    """Destination path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-443-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-444-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py:445:class VMDeviceConvertResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-446-    result: bool
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-447-    """Whether the conversion operation was successful."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-448-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-449-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-450-@single_argument_args('vm_virtual_size')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-451-class VMDeviceVirtualSizeArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-452-    path: str
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-453-    """Absolute path to the disk image."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-454-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-455-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-456-class VMDeviceVirtualSizeResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-457-    result: int
/usr/lib/python3/dist-packages/middlewared/api/v25_10_3/vm_device.py-458-    """The virtual size of the disk image in bytes."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py:24:    'VMDeviceConvertArgs', 'VMDeviceConvertResult',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-25-]
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-26-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-27-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-28-class VMCDROMDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-29-    dtype: Literal['CDROM']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-30-    """Device type identifier for CD-ROM/DVD devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-31-    path: NonEmptyString = Field(pattern=r'^[^{}]*$')
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-32-    """Path must not contain "{", "}" characters, and it should start with "/mnt/"."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-33-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-34-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-35-class VMDisplayDevice(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-36-    dtype: Literal['DISPLAY']
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-37-    """Device type identifier for display/graphics devices."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-38-    resolution: Literal[
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-39-        '1920x1200', '1920x1080', '1600x1200', '1600x900',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-40-        '1400x1050', '1280x1024', '1280x720',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-41-        '1024x768', '800x600', '640x480',
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-42-    ] = '1024x768'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-43-    """Screen resolution for the virtual display."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-44-    port: int | None = Field(default=None, ge=5900, le=65535)
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-45-    """VNC/SPICE port number for remote display access. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-46-    web_port: int | None = None
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-47-    """Web-based display access port number. `null` for auto-assignment."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-48-    bind: NonEmptyString = '127.0.0.1'
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-49-    """IP address to bind the display server to."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py:437:class VMDeviceConvertArgs(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-438-    source: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-439-    """Source path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-440-    destination: NonEmptyString
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-441-    """Destination path for the conversion (disk image file or ZFS volume)."""
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-442-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-443-
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py:444:class VMDeviceConvertResult(BaseModel):
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-445-    result: bool
/usr/lib/python3/dist-packages/middlewared/api/v25_10_0/vm_device.py-446-    """Whether the conversion operation was successful."