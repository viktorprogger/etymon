<?php

namespace App\Models;

use Illuminate\Database\Eloquent\Model;
use App\Contracts\CacheableInterface;

class User extends Model implements CacheableInterface
{
    protected $table = 'users';
    
    public function getName(): string
    {
        return $this->name;
    }
    
    public function setName(string $name): void
    {
        $this->name = $name;
    }
    
    private function validateName(string $name): bool
    {
        return !empty($name);
    }
}
